package gallery

import (
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"ruehrstaat-backend/db/entities"
	"ruehrstaat-backend/errors"

	"github.com/google/uuid"
)

type viewers struct {
	plain, member, owner, editor, admin *entities.User
}

func newViewers() viewers {
	return viewers{
		plain:  &entities.User{ID: uuid.New()},
		member: &entities.User{ID: uuid.New(), IsSquadronMember: true},
		owner:  &entities.User{ID: uuid.New(), IsSquadronMember: true},
		editor: &entities.User{ID: uuid.New(), IsEditor: true},
		admin:  &entities.User{ID: uuid.New(), IsAdmin: true},
	}
}

func TestPermissionMatrix(t *testing.T) {
	v := newViewers()
	visible := &entities.GalleryImage{ID: uuid.New(), UploadedByID: v.owner.ID}
	hidden := &entities.GalleryImage{ID: uuid.New(), UploadedByID: v.owner.ID, Hidden: true}

	cases := []struct {
		name                                      string
		viewer                                    *entities.User
		seeVisible, seeHidden, upload, edit, hide bool
	}{
		{"visitor", nil, true, false, false, false, false},
		{"logged in", v.plain, true, false, false, false, false},
		{"member", v.member, true, false, true, false, false},
		{"owner", v.owner, true, true, true, true, false},
		{"editor", v.editor, true, true, true, true, true},
		{"admin", v.admin, true, true, true, true, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := [5]bool{
				CanSeeImage(c.viewer, visible),
				CanSeeImage(c.viewer, hidden),
				CanUpload(c.viewer),
				CanEditImage(c.viewer, visible),
				CanHide(c.viewer),
			}
			want := [5]bool{c.seeVisible, c.seeHidden, c.upload, c.edit, c.hide}
			if got != want {
				t.Errorf("got %v, want %v", got, want)
			}
		})
	}
}

func TestImageAccess(t *testing.T) {
	v := newViewers()
	visible := &entities.GalleryImage{ID: uuid.New(), UploadedByID: v.owner.ID}
	hidden := &entities.GalleryImage{ID: uuid.New(), UploadedByID: v.owner.ID, Hidden: true}

	cases := []struct {
		name       string
		user       *entities.User
		img        *entities.GalleryImage
		setsHidden bool
		want       *errors.RstError
	}{
		{"owner edits", v.owner, visible, false, nil},
		{"owner edits own hidden image", v.owner, hidden, false, nil},
		{"owner may not hide", v.owner, visible, true, ErrHideStaff},
		{"owner may not unhide", v.owner, hidden, true, ErrHideStaff},
		{"other member gets 403 for a visible image", v.member, visible, false, ErrNotOwner},
		{"other member gets 404 for a hidden image", v.member, hidden, false, ErrImageNotFound},
		{"logged in user gets 404 for a hidden image", v.plain, hidden, true, ErrImageNotFound},
		{"editor edits and hides", v.editor, visible, true, nil},
		{"admin unhides", v.admin, hidden, true, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := ImageAccess(c.user, c.img, c.setsHidden); got != c.want {
				t.Errorf("got %v, want %v", got, c.want)
			}
		})
	}
}

func TestValidation(t *testing.T) {
	cases := []struct {
		name string
		got  *errors.RstError
		want *errors.RstError
	}{
		{"empty image title", ValidateImageTitle(""), nil},
		{"image title of 120 runes", ValidateImageTitle(strings.Repeat("ä", 120)), nil},
		{"image title of 121 runes", ValidateImageTitle(strings.Repeat("ä", 121)), ErrInvalidTitle},
		{"padded image title", ValidateImageTitle("  " + strings.Repeat("a", 120) + "  "), nil},
		{"empty description", ValidateDescription(""), nil},
		{"description of 1000 runes", ValidateDescription(strings.Repeat("ü", 1000)), nil},
		{"description of 1001 runes", ValidateDescription(strings.Repeat("ü", 1001)), ErrInvalidDescription},
		{"empty album title", ValidateAlbumTitle(""), ErrInvalidAlbumTitle},
		{"blank album title", ValidateAlbumTitle("   "), ErrInvalidAlbumTitle},
		{"album title", ValidateAlbumTitle("Carrier launches"), nil},
		{"album title of 121 runes", ValidateAlbumTitle(strings.Repeat("a", 121)), ErrInvalidAlbumTitle},
	}
	for _, c := range cases {
		if c.got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, c.got, c.want)
		}
	}
}

func TestCursorRoundTrip(t *testing.T) {
	// Postgres keeps microseconds; the cursor must keep them exactly or a page boundary skips or repeats images.
	at := time.Date(2026, 12, 6, 13, 45, 7, 123456000, time.FixedZone("CET", 3600))
	in := Cursor{CreatedAt: at, ID: uuid.New()}
	out, err := DecodeCursor(EncodeCursor(in))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !out.CreatedAt.Equal(in.CreatedAt) || out.ID != in.ID {
		t.Fatalf("got %+v, want %+v", out, in)
	}
	if strings.ContainsAny(EncodeCursor(in), "+/=") {
		t.Fatal("cursor is not URL-safe")
	}
}

func TestDecodeCursorRejects(t *testing.T) {
	enc := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	for name, value := range map[string]string{
		"not base64":   "!!!",
		"no separator": enc("2026-12-06T12:00:00Z"),
		"bad time":     enc("yesterday|" + uuid.NewString()),
		"bad id":       enc("2026-12-06T12:00:00Z|nope"),
		"empty parts":  enc("|"),
	} {
		if _, err := DecodeCursor(value); err != ErrInvalidCursor {
			t.Errorf("%s: got %v, want ErrInvalidCursor", name, err)
		}
	}
}
