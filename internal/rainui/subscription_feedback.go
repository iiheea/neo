package rainui

import (
	"rain/internal/client"
	"time"
)

func (s *subScene) stepFeedback(result client.SubscriptionResult, now time.Time, dt float64) bool {
	target := 0.0
	if result.Message != "" && now.Before(result.Until) {
		s.feedbackResult = result
		target = 1
	}
	if s.feedback.target != target {
		s.feedback.to(target)
	}
	before := s.feedback.value
	s.feedback.step(dt)
	if s.feedback.value == 0 && target == 0 {
		s.feedbackResult = client.SubscriptionResult{}
		s.feedbackLines, s.feedbackText = nil, ""
	}
	return before != s.feedback.value
}

func (g *Game) subscriptionFeedbackHeight(s *subScene, width float64) float64 {
	if s.feedback.value <= 0 {
		return 0
	}
	return (float64(len(g.subscriptionFeedbackLines(s, width)))*21 + 8) * s.feedback.value
}

func (g *Game) subscriptionFeedbackLines(s *subScene, width float64) []string {
	if s.feedbackLines == nil || s.feedbackText != s.feedbackResult.Message || s.feedbackWidth != width || s.feedbackScale != g.scale {
		s.feedbackLines = g.wrap(s.feedbackResult.Message, 14, max(1, width-42))
		s.feedbackText, s.feedbackWidth, s.feedbackScale = s.feedbackResult.Message, width, g.scale
	}
	return s.feedbackLines
}

func (g *Game) subscriptionFeedbackArea(s *subScene, box rect, collapsed float64) rect {
	height := g.subscriptionFeedbackHeight(s, box.w)
	return rect{box.x + 21, box.y + collapsed - 35 - height, box.w - 42, height}
}
