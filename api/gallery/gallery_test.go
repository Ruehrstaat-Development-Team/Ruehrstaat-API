package gallery

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"ruehrstaat-backend/db/entities"
	"ruehrstaat-backend/services/gallery"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestNullableTellsOmittedFromNull(t *testing.T) {
	id := uuid.New()
	cases := []struct {
		name     string
		body     string
		set      bool
		wantNil  bool
		wantBody bool
	}{
		{"omitted", `{}`, false, true, true},
		{"null", `{"albumId":null}`, true, true, true},
		{"value", `{"albumId":"` + id.String() + `"}`, true, false, true},
		{"invalid", `{"albumId":"nope"}`, true, true, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			body := updateImageBody{}
			err := json.Unmarshal([]byte(c.body), &body)
			if (err == nil) != c.wantBody {
				t.Fatalf("unmarshal error %v", err)
			}
			if err != nil {
				return
			}
			if body.AlbumID.Set != c.set || (body.AlbumID.Value == nil) != c.wantNil {
				t.Fatalf("got %+v", body.AlbumID)
			}
			if body.AlbumID.Value != nil && *body.AlbumID.Value != id {
				t.Fatalf("got %v, want %v", *body.AlbumID.Value, id)
			}
		})
	}
}

func TestIDValue(t *testing.T) {
	if v := idValue(nil); v != nil {
		t.Fatalf("got %#v, want untyped nil", v)
	}
	id := uuid.New()
	if v := idValue(&id); v != id {
		t.Fatalf("got %#v", v)
	}
}

func TestParseImageFilter(t *testing.T) {
	id := uuid.New()
	cursor := gallery.EncodeCursor(gallery.Cursor{CreatedAt: time.Now(), ID: id})
	cases := []struct {
		name                   string
		album, carrier, cursor string
		wantErr                bool
		check                  func(*imageFilter) bool
	}{
		{"none", "", "", "", false, func(f *imageFilter) bool {
			return !f.noAlbum && f.albumID == nil && f.carrierID == nil && f.cursor == nil
		}},
		{"album", id.String(), "", "", false, func(f *imageFilter) bool { return f.albumID != nil && *f.albumID == id }},
		{"without album", "none", "", "", false, func(f *imageFilter) bool { return f.noAlbum && f.albumID == nil }},
		{"carrier", "", id.String(), "", false, func(f *imageFilter) bool { return f.carrierID != nil && *f.carrierID == id }},
		{"cursor", "", "", cursor, false, func(f *imageFilter) bool { return f.cursor != nil && f.cursor.ID == id }},
		{"bad album", "x", "", "", true, nil},
		{"bad carrier", "", "x", "", true, nil},
		{"bad cursor", "", "", "x", true, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f, err := parseImageFilter(c.album, c.carrier, c.cursor)
			if (err != nil) != c.wantErr {
				t.Fatalf("error %v", err)
			}
			if err == nil && !c.check(f) {
				t.Fatalf("unexpected filter %+v", f)
			}
		})
	}
}

// dryRun builds SQL with the Postgres dialect without a database.
func dryRun(t *testing.T) *gorm.DB {
	t.Helper()
	conn, err := gorm.Open(postgres.New(postgres.Config{DSN: "host=127.0.0.1 port=1 sslmode=disable"}), &gorm.Config{DryRun: true, DisableAutomaticPing: true})
	if err != nil {
		t.Fatalf("open dry run: %v", err)
	}
	return conn
}

func TestVisibleToScope(t *testing.T) {
	conn := dryRun(t)
	member := &entities.User{ID: uuid.New(), IsSquadronMember: true}
	cases := []struct {
		name    string
		viewer  *entities.User
		want    string
		notWant string
	}{
		{"visitor", nil, `AND gallery_images.hidden = $2`, "uploaded_by_id"},
		// The OR must stay in parentheses, or it would bypass the other filters.
		{"logged in", member, `AND ((gallery_images.hidden = $2 OR gallery_images.uploaded_by_id = $3))`, ""},
		{"staff", &entities.User{ID: uuid.New(), IsEditor: true}, "", "hidden"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			stmt := conn.Model(&entities.GalleryImage{}).Scopes(visibleTo(c.viewer)).Where("gallery_images.album_id = ?", uuid.New()).
				Find(&[]entities.GalleryImage{}).Statement
			sql := stmt.SQL.String()
			if c.want != "" && !strings.Contains(sql, c.want) {
				t.Errorf("SQL %q lacks %q", sql, c.want)
			}
			if c.notWant != "" && strings.Contains(sql, c.notWant) {
				t.Errorf("SQL %q contains %q", sql, c.notWant)
			}
		})
	}
}

func TestImageFilterSQL(t *testing.T) {
	conn := dryRun(t)
	id := uuid.New()
	f, err := parseImageFilter("none", id.String(), gallery.EncodeCursor(gallery.Cursor{CreatedAt: time.Now(), ID: id}))
	if err != nil {
		t.Fatal(err)
	}
	sql := conn.Model(&entities.GalleryImage{}).Scopes(f.apply).Find(&[]entities.GalleryImage{}).Statement.SQL.String()
	for _, part := range []string{
		"gallery_images.album_id IS NULL",
		"gallery_images.carrier_id = $1",
		"(gallery_images.created_at, gallery_images.id) < ($2, $3)",
	} {
		if !strings.Contains(sql, part) {
			t.Errorf("SQL %q lacks %q", sql, part)
		}
	}
}

func TestListImagesRejectsBadFiltersBeforeQuerying(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, query := range []string{"album=x", "carrier=x", "cursor=x"} {
		t.Run(query, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(recorder)
			ctx.Request = httptest.NewRequest(http.MethodGet, "/v1/public/gallery/images?"+query, nil)
			publicListImages(ctx)
			if recorder.Code != http.StatusBadRequest {
				t.Fatalf("status %d, body %s", recorder.Code, recorder.Body.String())
			}
		})
	}
}

func TestWriteRoutesRequireLogin(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Setenv("JWT_IDENTITY_SECRET", strings.Repeat("i", 32))
	t.Setenv("FRONTEND_URL", "https://app.example")
	t.Setenv("BACKEND_URL", "https://api.example")

	id := gin.Params{{Key: "id", Value: uuid.NewString()}}
	cases := []struct {
		name    string
		handler gin.HandlerFunc
		method  string
		params  gin.Params
	}{
		{"list images", viewerListImages, http.MethodGet, nil},
		{"list albums", viewerListAlbums, http.MethodGet, nil},
		{"upload image", uploadImage, http.MethodPost, nil},
		{"update image", updateImage, http.MethodPatch, id},
		{"delete image", deleteImage, http.MethodDelete, id},
		{"create album", createAlbum, http.MethodPost, nil},
		{"update album", updateAlbum, http.MethodPatch, id},
		{"delete album", deleteAlbum, http.MethodDelete, id},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(recorder)
			req := httptest.NewRequest(c.method, "https://api.example/v1/gallery/x", strings.NewReader(`{}`))
			req.Header.Set("Origin", "https://app.example")
			req.Header.Set("Content-Type", "application/json")
			ctx.Request = req
			ctx.Params = c.params
			c.handler(ctx)
			if recorder.Code != http.StatusUnauthorized {
				t.Fatalf("status %d, body %s", recorder.Code, recorder.Body.String())
			}
		})
	}
}
