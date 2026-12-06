package gallery

import (
	"encoding/json"
	"time"

	"ruehrstaat-backend/services/media"

	"github.com/google/uuid"
)

// nullable tells an omitted JSON field (Set false) from an explicit null (Set true, Value nil).
type nullable[T any] struct {
	Set   bool
	Value *T
}

func (n *nullable[T]) UnmarshalJSON(data []byte) error {
	n.Set = true
	if string(data) == "null" {
		n.Value = nil
		return nil
	}
	var v T
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	n.Value = &v
	return nil
}

type updateImageBody struct {
	Title       *string             `json:"title"`
	Description *string             `json:"description"`
	AlbumID     nullable[uuid.UUID] `json:"albumId"`
	CarrierID   nullable[uuid.UUID] `json:"carrierId"`
	Hidden      *bool               `json:"hidden"`
}

type createAlbumBody struct {
	Title       string `json:"title"`
	Description string `json:"description"`
}

type updateAlbumBody struct {
	Title        *string             `json:"title"`
	Description  *string             `json:"description"`
	CoverImageID nullable[uuid.UUID] `json:"coverImageId"`
}

type imageResponse struct {
	ID     uuid.UUID  `json:"id"`
	Width  int        `json:"width"`
	Height int        `json:"height"`
	URLs   media.URLs `json:"urls"`
}

type carrierRef struct {
	ID       uuid.UUID `json:"id"`
	Name     string    `json:"name"`
	Callsign string    `json:"callsign"`
}

type userRef struct {
	ID       uuid.UUID `json:"id"`
	CmdrName string    `json:"cmdrName"`
}

type imageItem struct {
	ID          uuid.UUID      `json:"id"`
	Title       string         `json:"title"`
	Description string         `json:"description"`
	AlbumID     *uuid.UUID     `json:"albumId"`
	Carrier     *carrierRef    `json:"carrier"`
	Uploader    *userRef       `json:"uploader"`
	Hidden      bool           `json:"hidden"`
	CreatedAt   time.Time      `json:"createdAt"`
	UpdatedAt   time.Time      `json:"updatedAt"`
	Image       *imageResponse `json:"image"`
}

type imagePage struct {
	Items      []imageItem `json:"items"`
	NextCursor *string     `json:"nextCursor"`
}

type albumResponse struct {
	ID           uuid.UUID      `json:"id"`
	Title        string         `json:"title"`
	Description  string         `json:"description"`
	CoverImageID *uuid.UUID     `json:"coverImageId"`
	Cover        *imageResponse `json:"cover"`
	ImageCount   int64          `json:"imageCount"`
	CreatedAt    time.Time      `json:"createdAt"`
	UpdatedAt    time.Time      `json:"updatedAt"`
}
