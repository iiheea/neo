package client

import (
	"time"
)

type subscriptionJob struct{ id, trigger string }

func (c *Controller) UpdateAll() {
	if c.maintenanceBlocked() {
		return
	}
	if c.check {
		c.notice("画面预览不会访问订阅", false)
		return
	}
	if c.busy || len(c.subscriptionQueue) > 0 {
		c.notice("请等待当前订阅操作完成", false)
		return
	}
	for _, s := range c.state.Subscriptions {
		if !s.Disabled {
			c.subscriptionQueue = append(c.subscriptionQueue, subscriptionJob{s.ID, "更新全部"})
		}
	}
	if len(c.subscriptionQueue) == 0 {
		c.notice("没有已启用的订阅", false)
		return
	}
	c.runNextSubscription()
	c.invalidate()
}

func (c *Controller) runNextSubscription() {
	if c.busy {
		return
	}
	for len(c.subscriptionQueue) > 0 {
		job := c.subscriptionQueue[0]
		c.subscriptionQueue = c.subscriptionQueue[1:]
		for _, s := range c.state.Subscriptions {
			if s.ID != job.id || s.Disabled {
				continue
			}
			c.updateSubscriptionWithTrigger(s, job.trigger)
			return
		}
	}
}

// Called from the owning UI thread even while minimized. No goroutine mutates
// the state, no idle invalidation, no redraw without new data. Failed attempts
// back off by the configured interval instead of retrying every frame.
func (c *Controller) Tick(now time.Time) {
	for id, result := range c.subscriptionResults {
		exists := false
		for _, sub := range c.state.Subscriptions {
			if sub.ID == id {
				exists = true
				break
			}
		}
		if !exists || !now.Before(result.Until) {
			delete(c.subscriptionResults, id)
			c.invalidate()
		}
	}
	if c.maintenanceBusy {
		return
	}
	c.tickHealth(now)
	c.tickLogRetention(now)
	if c.check || !c.state.Settings.AutoUpdate || now.Before(c.nextPlanCheck) {
		return
	}
	c.nextPlanCheck = now.Add(time.Minute)
	if c.busy || len(c.subscriptionQueue) > 0 {
		return
	}
	interval := time.Duration(c.state.Settings.UpdateHours()) * time.Hour
	for _, s := range c.state.Subscriptions {
		last := s.UpdatedAt
		if s.AttemptedAt.After(last) {
			last = s.AttemptedAt
		}
		if attempt := c.subscriptionAttempts[s.ID]; attempt.After(last) {
			last = attempt
		}
		if !s.Disabled && (last.IsZero() || !now.Before(last.Add(interval))) {
			c.subscriptionQueue = append(c.subscriptionQueue, subscriptionJob{s.ID, "定时更新"})
		}
	}
	c.runNextSubscription()
}
