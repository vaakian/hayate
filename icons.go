package main

import "github.com/egoist/mygo/ui"

// icon makes a 24×24 line icon, drawn in the color of the text.
func icon(body string) *ui.SVG {
	return ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round">` + body + `</svg>`))
}

var (
	icAll      = icon(`<rect x="3" y="4" width="18" height="16" rx="2"/><path d="M3 9h18M8 4v16"/>`)
	icDown     = icon(`<path d="M12 4v12"/><path d="m6 11 6 6 6-6"/><path d="M5 20h14"/>`)
	icUp       = icon(`<path d="M12 20V8"/><path d="m6 13 6-6 6 6"/><path d="M5 4h14"/>`)
	icDone     = icon(`<circle cx="12" cy="12" r="9"/><path d="m8 12 3 3 5-6"/>`)
	icPaused   = icon(`<circle cx="12" cy="12" r="9"/><path d="M10 9v6M14 9v6"/>`)
	icNetwork  = icon(`<circle cx="12" cy="12" r="9"/><path d="M3 12h18"/><path d="M12 3a14 14 0 0 1 0 18a14 14 0 0 1 0-18"/>`)
	icSearch   = icon(`<circle cx="11" cy="11" r="7"/><path d="m20 20-3.5-3.5"/>`)
	icPlus     = icon(`<path d="M12 5v14M5 12h14"/>`)
	icPause    = icon(`<path d="M9 5v14M15 5v14"/>`)
	icPlay     = icon(`<path d="M7 4.5v15l12-7.5z"/>`)
	icTrash    = icon(`<path d="M4 7h16M10 11v6M14 11v6"/><path d="M6 7l1 13h10l1-13"/><path d="M9 7V4h6v3"/>`)
	icGear     = icon(`<path d="M4 6h10M18 6h2M4 12h4M12 12h8M4 18h12M20 18h0"/><circle cx="16" cy="6" r="2"/><circle cx="10" cy="12" r="2"/><circle cx="18" cy="18" r="2"/>`)
	icFolder   = icon(`<path d="M20 20a2 2 0 0 0 2-2V8a2 2 0 0 0-2-2h-7.9a2 2 0 0 1-1.7-.9l-.8-1.2A2 2 0 0 0 7.9 3H4a2 2 0 0 0-2 2v13a2 2 0 0 0 2 2Z"/>`)
	icRefresh  = icon(`<path d="M20 11a8 8 0 1 0-2.3 5.7"/><path d="M20 4v7h-7"/>`)
	icError    = icon(`<circle cx="12" cy="12" r="9"/><path d="M12 7v6M12 17h.01"/>`)
	icMetadata = icon(`<circle cx="12" cy="12" r="9"/><path d="M12 7v5l3 2"/>`)
)
