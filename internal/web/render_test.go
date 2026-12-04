package web

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRenderFailureDoesNotWritePartialPage(t *testing.T) {
	app := &App{Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	for _, name := range []string{"render", "renderWithHead"} {
		t.Run(name, func(t *testing.T) {
			w := httptest.NewRecorder()
			// date requires time.Time: this fails after the viewer has written its header.
			data := map[string]any{
				"Title": "partial-page-marker", "Heading": "partial-page-marker",
				"Version": 1, "Current": 1, "Updated": "not a time",
			}
			if name == "render" {
				app.render(w, http.StatusOK, "viewer", data)
			} else {
				app.renderWithHead(w, http.StatusOK, "viewer", data, `<meta name="extra-marker">`)
			}
			if w.Code != http.StatusInternalServerError {
				t.Errorf("status = %d, want 500", w.Code)
			}
			if strings.Contains(w.Body.String(), "partial-page-marker") || strings.Contains(w.Body.String(), "extra-marker") || strings.Contains(w.Body.String(), "<!DOCTYPE") {
				t.Error("response contains partial template output")
			}
			if got := w.Body.String(); got != "Internal Server Error\n" {
				t.Errorf("error body = %q", got)
			}
		})
	}
}
