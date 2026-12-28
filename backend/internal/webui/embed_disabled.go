//go:build !embed_ui

package webui

import "net/http"

const Embedded = false

func Handler() http.Handler {
	return nil
}
