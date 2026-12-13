package client

import "rain/internal/kernel"

// Called once when the user requests service diagnostics, never on a timer.
func (c *Controller) DiagnosticRoute() (kernel.DiagnosticRouteContext, bool) {
	return c.core.DiagnosticRoute()
}
