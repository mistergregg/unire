// Package envvar reads Kennel's environment variables. Kennel was called Unire,
// so an install set up before the rename may still set UNIRE_ variables (in an
// Unraid template, say); they keep working.
package envvar

import (
	"os"
	"strings"
)

// Get returns KENNEL_<name>, or UNIRE_<name> when that is not set.
func Get(name string) string {
	if v, ok := os.LookupEnv("KENNEL_" + name); ok {
		return v
	}
	return os.Getenv("UNIRE_" + name)
}

// legacyImages are sandbox images published before the rename, with the image
// that replaced each. An install that still names one gets the new one, so it
// keeps getting updates.
var legacyImages = map[string]string{
	"ghcr.io/mistergregg/unire-sandbox": "ghcr.io/mistergregg/kennel-sandbox",
	"unire-sandbox":                     "kennel-sandbox",
}

// Image returns image with a sandbox image name from before the rename
// replaced by its new name. The tag is kept; other images are returned as they are.
func Image(image string) string {
	name, tag := image, ""
	if i := strings.LastIndex(image, ":"); i > strings.LastIndex(image, "/") {
		name, tag = image[:i], image[i:]
	}
	if n, ok := legacyImages[name]; ok {
		return n + tag
	}
	return image
}
