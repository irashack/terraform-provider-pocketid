package client

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"sort"
)

// ApplicationImage names one of Pocket ID's application images
// (controller/app_images_controller.go, the same in 2.14.0 to 2.17.0).
type ApplicationImage string

const (
	ApplicationImageLogoLight             ApplicationImage = "logo_light"
	ApplicationImageLogoDark              ApplicationImage = "logo_dark"
	ApplicationImageEmailLogo             ApplicationImage = "email_logo"
	ApplicationImageBackground            ApplicationImage = "background"
	ApplicationImageFavicon               ApplicationImage = "favicon"
	ApplicationImageDefaultProfilePicture ApplicationImage = "default_profile_picture"
)

// applicationImageExtensions is adapted from Pocket ID 2.17.0's
// utils.GetImageMimeType (BSD 2-Clause License; see THIRD_PARTY_NOTICES.md):
// the file extensions it accepts for an image, and the type it serves each
// as. The server takes an upload's type from its file name, not its content.
var applicationImageExtensions = map[string]string{
	"jpg":  "image/jpeg",
	"jpeg": "image/jpeg",
	"png":  "image/png",
	"svg":  "image/svg+xml",
	"ico":  "image/x-icon",
	"gif":  "image/gif",
	"webp": "image/webp",
	"avif": "image/avif",
	"heic": "image/heic",
}

type applicationImageRoute struct {
	// path follows /api/application-assets/ (reads) and
	// /api/admin/application-assets/ (uploads and removals).
	path string
	// adminRead: only the admin route serves the image (the default profile
	// picture); the others are public.
	adminRead bool
	// light is the logo's ?light= value; empty for other images.
	light string
	// extensions the upload handler accepts; nil for every extension in
	// applicationImageExtensions.
	extensions []string
	// deletable: the server has a DELETE route for the image (logo,
	// background and default profile picture only).
	deletable bool
}

var applicationImageRoutes = map[ApplicationImage]applicationImageRoute{
	ApplicationImageLogoLight:  {path: "logo", light: "true", deletable: true},
	ApplicationImageLogoDark:   {path: "logo", light: "false", deletable: true},
	ApplicationImageEmailLogo:  {path: "email", extensions: []string{"jpeg", "jpg", "png"}},
	ApplicationImageBackground: {path: "background", deletable: true},
	// updateFaviconHandler accepts SVG, PNG and ICO.
	ApplicationImageFavicon:               {path: "favicon", extensions: []string{"ico", "png", "svg"}},
	ApplicationImageDefaultProfilePicture: {path: "default-profile-picture", deletable: true, adminRead: true},
}

// MaxApplicationImageBytes is the largest image this provider uploads.
// Pocket ID itself sets no size limit on application images.
const MaxApplicationImageBytes = maxUploadBytes

// ApplicationImages returns every image name, sorted.
func ApplicationImages() []ApplicationImage {
	images := make([]ApplicationImage, 0, len(applicationImageRoutes))
	for image := range applicationImageRoutes {
		images = append(images, image)
	}
	sort.Slice(images, func(i, j int) bool { return images[i] < images[j] })
	return images
}

// Valid reports whether image is one of Pocket ID's application images.
func (image ApplicationImage) Valid() bool {
	_, ok := applicationImageRoutes[image]
	return ok
}

// Extensions returns the lower-case file extensions Pocket ID accepts for
// image, sorted.
func (image ApplicationImage) Extensions() []string {
	route := applicationImageRoutes[image]
	if route.extensions != nil {
		return slices.Clone(route.extensions)
	}
	extensions := make([]string, 0, len(applicationImageExtensions))
	for extension := range applicationImageExtensions {
		extensions = append(extensions, extension)
	}
	sort.Strings(extensions)
	return extensions
}

// Deletable reports whether Pocket ID can remove image. The e-mail logo and
// the favicon have no DELETE route: they can only be replaced.
func (image ApplicationImage) Deletable() bool {
	return applicationImageRoutes[image].deletable
}

// ErrApplicationImageNotDeletable is returned for an image Pocket ID cannot
// remove; nothing is sent.
var ErrApplicationImageNotDeletable = errors.New("this image cannot be removed: Pocket ID only replaces it")

// route returns the image's path for a read (write false) or an upload or
// removal (write true), and the query that selects it (the light or dark
// logo).
func (image ApplicationImage) route(write bool) (string, url.Values, error) {
	route, ok := applicationImageRoutes[image]
	if !ok {
		return "", nil, fmt.Errorf("%w: unknown application image %q", ErrInvalidIdentifier, string(image))
	}
	query := url.Values{}
	if route.light != "" {
		query.Set("light", route.light)
	}
	if write || route.adminRead {
		return "/api/admin/application-assets/" + route.path, query, nil
	}
	return "/api/application-assets/" + route.path, query, nil
}

// endpoint is the image's path and query as one string, for an upload or a
// removal.
func (image ApplicationImage) endpoint() (string, error) {
	path, query, err := image.route(true)
	if err != nil {
		return "", err
	}
	if len(query) > 0 {
		path += "?" + query.Encode()
	}
	return path, nil
}

// UploadApplicationImage replaces image with content, a file whose type is
// given by extension (lower case, one Pocket ID accepts for the image). It is
// sent once and never retried.
func (c *Client) UploadApplicationImage(ctx context.Context, image ApplicationImage, extension string, content []byte) error {
	endpoint, err := image.endpoint()
	if err != nil {
		return err
	}
	if !slices.Contains(image.Extensions(), extension) {
		return fmt.Errorf("%w: Pocket ID does not accept a .%s file for the %s", ErrInvalidUpload, extension, string(image))
	}
	_, err = c.upload(ctx, http.MethodPut, endpoint, MultipartFile{
		FieldName:   "file",
		FileName:    "image." + extension,
		ContentType: applicationImageExtensions[extension],
		Content:     content,
	}, MaxApplicationImageBytes)
	return err
}

// GetApplicationImage returns the image that was uploaded for image, as
// Pocket ID serves it now (it strips metadata from JPEG, PNG and WebP files on
// upload, so the bytes can differ from the file sent). When there is none, the
// error satisfies IsNotFound(err, ResourceImage). Pocket ID copies its bundled
// e-mail logo, favicon and background into place at startup unless an
// administrator deleted them, so those are always found.
//
// Pocket ID lets caches keep an image for 15 minutes and serve it stale for a
// day (utils.SetCacheControlHeader), so the read goes through
// getBinaryUncached: a URL no cache has seen and request headers that ask
// caches to revalidate. Like every read it is retried after a transient
// failure, with a new nocache value each time.
func (c *Client) GetApplicationImage(ctx context.Context, image ApplicationImage) ([]byte, error) {
	path, query, err := image.route(false)
	if err != nil {
		return nil, err
	}
	// Pocket ID 2.15.0+ answers a GET without it with its bundled logo when
	// none was uploaded; 2.14.0 ignores it and never does.
	query.Set("default", "false")
	body, _, err := c.getBinaryUncached(ctx, path, query, 0)
	return body, err
}

// DeleteApplicationImage removes image. An image that is already gone
// answers IsNotFound(err, ResourceImage). For an image Pocket ID cannot remove
// it returns ErrApplicationImageNotDeletable without a request.
func (c *Client) DeleteApplicationImage(ctx context.Context, image ApplicationImage) error {
	endpoint, err := image.endpoint()
	if err != nil {
		return err
	}
	if !image.Deletable() {
		return ErrApplicationImageNotDeletable
	}
	_, err = c.doRequest(ctx, http.MethodDelete, endpoint, nil)
	return err
}
