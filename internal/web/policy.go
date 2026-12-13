package web

import (
	"fmt"
	"html"
	"regexp"
	"strings"
)

var origin = regexp.MustCompile(`^https://[a-z0-9.-]+(:\d{1,5})?$|^http://(localhost|127\.0\.0\.1)(:\d{1,5})?$`)

// FramingPolicy says who may show the page inside a frame: the app itself, plus the sites named in
// setting (space-separated origins, https only except on this machine). It also returns how many
// values were refused, so the caller can say so.
func FramingPolicy(setting string) (policy string, refused int) {
	allowed := []string{"'self'"}
	for _, wanted := range strings.Fields(setting) {
		if origin.MatchString(wanted) {
			allowed = append(allowed, wanted)
		} else {
			refused++
		}
	}
	return "frame-ancestors " + strings.Join(allowed, " "), refused
}

// ContentPolicy is sent with every answer: the page may load and run only its own files, and be
// framed only as FramingPolicy allows.
func ContentPolicy(setting string) (policy string, refused int) {
	framing, refused := FramingPolicy(setting)
	return "default-src 'self'; script-src 'self'; object-src 'none'; base-uri 'none'; " + framing, refused
}

var publicAddress = regexp.MustCompile(`^https://[A-Za-z0-9.-]+(:\d{1,5})?(/[A-Za-z0-9._~/%-]*)?$`)

const (
	shareTitle = "blipwatch"
	shareText  = "Live ships and aircraft over the Nordics. Pirates, UFOs and my granny: probably none of them."
)

// ShareTags returns link-preview tags for the page's head, so a link pasted on a social site shows
// a title, a line of text and a picture (D36). Empty unless the public address is set; both values
// must be https addresses.
func ShareTags(publicURL, image string) (string, error) {
	publicURL, image = strings.TrimSpace(publicURL), strings.TrimSpace(image)
	settings := []struct{ name, value string }{
		{"BLIPWATCH_PUBLIC_URL", publicURL}, {"BLIPWATCH_SHARE_IMAGE", image},
	}
	for _, setting := range settings {
		if setting.value != "" && !publicAddress.MatchString(setting.value) {
			return "", fmt.Errorf("%s must be an https address", setting.name)
		}
	}
	if publicURL == "" {
		return "", nil
	}
	card := "summary"
	if image != "" {
		card = "summary_large_image"
	}
	var tags strings.Builder
	property := func(key, value string) {
		fmt.Fprintf(&tags, "<meta property=\"%s\" content=\"%s\">\n", key, html.EscapeString(value))
	}
	named := func(key, value string) {
		fmt.Fprintf(&tags, "<meta name=\"%s\" content=\"%s\">\n", key, html.EscapeString(value))
	}
	property("og:type", "website")
	property("og:site_name", shareTitle)
	property("og:title", shareTitle)
	property("og:description", shareText)
	property("og:url", publicURL)
	if image != "" {
		property("og:image", image)
	}
	named("description", shareText)
	named("twitter:card", card)
	if image != "" {
		named("twitter:image", image)
	}
	fmt.Fprintf(&tags, "<link rel=\"canonical\" href=\"%s\">\n", html.EscapeString(publicURL))
	return tags.String(), nil
}
