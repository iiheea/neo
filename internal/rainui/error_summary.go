package rainui

import (
	"strings"
	"unicode/utf8"
)

// Keep actionable input hints. Raw technical details belong in bounded logs,
// rather than an arbitrarily tall notice or error paragraph.
func errorSummary(message string) string {
	if utf8.RuneCountInString(message) > 40 || strings.ContainsAny(message, "\r\n") {
		return "操作失败，请查看日志"
	}
	return message
}

func (g *Game) recordDetailedUIError() {
	message := g.modalUIError
	if message == "" {
		message = g.view.ModalError
	}
	if message == g.lastDetailedUIError {
		return
	}
	g.lastDetailedUIError = message
	if message != "" && errorSummary(message) != message {
		g.controller.LogDetail(message)
	}
}
