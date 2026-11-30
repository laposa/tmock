package components

import (
	g "maragu.dev/gomponents"
	h "maragu.dev/gomponents/html"
)

// LoadingBar is a thin bar along the top of the window, shown while any htmx request is
// in flight (I16). It is CSS only: htmx 4 puts htmx-request on the element that sent the
// request, and the bar shows while the document has one, after a short delay so that
// fast requests do not flicker. It is decoration (aria-hidden); a button that sent a
// request shows its own busy state (button.go).
func LoadingBar() g.Node {
	return h.Div(h.Class("loading-bar"), h.Aria("hidden", "true"))
}
