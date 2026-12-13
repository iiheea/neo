package client

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/url"
	"rain/internal/importer"
	"rain/internal/kernel"
	"rain/internal/model"
	"strings"
	"time"
)

func (u *Controller) beginNetwork(id string) (context.Context, uint64) {
	ctx, cancel := context.WithCancel(context.Background())
	u.networkCancel = cancel
	u.busy = true
	u.busyID = id
	u.request++
	return ctx, u.request
}
func (u *Controller) cancelNetwork() {
	if u.networkCancel != nil {
		action := "订阅操作"
		if u.busyID == "warp" {
			action = "WARP 注册"
		} else if u.activeRecord != nil {
			action = u.activeRecord.Trigger
		}
		u.core.Log(action + "已取消")
		u.networkCancel()
	}
	u.request++
	u.networkCancel = nil
	u.busy = false
	u.busyID = ""
	u.activeRecord = nil
}
func (u *Controller) finishNetwork(token uint64) bool {
	if token != u.request {
		return false
	}
	if u.networkCancel != nil {
		u.networkCancel()
	}
	u.networkCancel = nil
	u.busy = false
	u.busyID = ""
	u.activeRecord = nil
	return true
}

func (u *Controller) submitImport() {
	if u.busy {
		return
	}
	mode, input, name := u.modal, strings.TrimSpace(u.source), strings.TrimSpace(u.name)
	address := input
	if input == "" {
		u.modalError = "请先填写内容"
		return
	}
	if mode == "subscription" && name == "" {
		u.modalError = "请填写订阅名称"
		return
	}
	ctx, token := u.beginNetwork("import")
	action := "导入节点"
	if mode == "subscription" {
		action = "添加订阅"
	}
	u.core.Log("开始" + action)
	proxyPort := u.subscriptionProxyPort()
	started := time.Now()
	if mode == "subscription" {
		u.activeRecord = newActiveRecord("import", name, address, "添加订阅", started)
	}
	u.modalError = ""
	u.networkJobs.Add(1)
	go func() {
		defer u.networkJobs.Done()
		subID := ""
		var fetched importer.FetchResult
		var err error
		if mode == "subscription" {
			var b [12]byte
			_, err = rand.Read(b[:])
			if err == nil {
				subID = hex.EncodeToString(b[:])
				fetched, err = importer.FetchSubscriptionViaProxy(ctx, input, proxyPort)
				input = fetched.Body
			}
		}
		var nodes []model.Node
		parseError := ""
		if err == nil {
			if mode == "subscription" {
				nodes, err = importer.ParseSubscription(input, subID)
			} else {
				nodes, err = importer.Parse(input, subID)
			}
			if err != nil {
				parseError = err.Error()
			}
			if err == nil && mode == "subscription" {
				err = importer.ValidateFetchedNodes(nodes)
			}
		}
		u.post(func() {
			if !u.finishNetwork(token) {
				return
			}
			if err != nil {
				u.core.Log(action + "失败：" + err.Error())
				if mode == "subscription" {
					next := u.state
					next.SubscriptionRecords = appendRecord(next.SubscriptionRecords, makeSubscriptionRecord(subID, name, address, "添加订阅", started, fetched.Status, 0, err, parseError))
					u.commit(next)
				}
				u.modalError = err.Error()
				return
			}
			next := u.state
			next.Nodes = append([]model.Node(nil), u.state.Nodes...)
			seen := make(map[string]bool, len(next.Nodes))
			for _, n := range next.Nodes {
				seen[n.ID] = true
			}
			added := 0
			for _, n := range nodes {
				if !seen[n.ID] {
					next.Nodes = append(next.Nodes, n)
					seen[n.ID] = true
					added++
				}
			}
			if len(next.Nodes) > 5000 {
				u.modalError = "目前最多保存 5000 个节点"
				u.core.Log(action + "失败：" + u.modalError)
				return
			}
			if mode == "subscription" {
				next.Subscriptions = append(append([]model.Subscription(nil), next.Subscriptions...), model.Subscription{ID: subID, Name: name, URL: address, UpdatedAt: time.Now(), AttemptedAt: time.Now(), Quota: fetched.Quota})
				next.SubscriptionRecords = appendRecord(next.SubscriptionRecords, makeSubscriptionRecord(subID, name, address, "添加订阅", started, fetched.Status, len(nodes), nil, ""))
			}
			next.RepairSelection()
			if u.commit(next) {
				u.core.Log(fmt.Sprintf("%s完成 · 新增 %d 个节点", action, added))
				u.modal = ""
				u.notice(fmt.Sprintf("已导入 %d 个新节点", added), false)
			}
		})
	}()
}

func (u *Controller) updateSubscription(s model.Subscription) {
	u.updateSubscriptionWithTrigger(s, "手动更新")
}

func (u *Controller) updateSubscriptionWithTrigger(s model.Subscription, trigger string) {
	if u.busy {
		u.notice("请等待当前订阅操作完成", false)
		return
	}
	ctx, token := u.beginNetwork(s.ID)
	if u.subscriptionResults == nil {
		u.subscriptionResults = map[string]SubscriptionResult{}
	}
	delete(u.subscriptionResults, s.ID)
	proxyPort := u.subscriptionProxyPort()
	u.invalidate()
	started := time.Now()
	u.activeRecord = newActiveRecord(s.ID, s.Name, s.URL, trigger, started)
	u.core.Log("开始更新订阅（" + s.Name + " · " + trigger + "）")
	if u.subscriptionAttempts == nil {
		u.subscriptionAttempts = map[string]time.Time{}
	}
	u.subscriptionAttempts[s.ID] = started
	u.networkJobs.Add(1)
	go func() {
		defer u.networkJobs.Done()
		fetched, err := importer.FetchSubscriptionViaProxy(ctx, s.URL, proxyPort)
		var nodes []model.Node
		parseError := ""
		if err == nil {
			nodes, err = importer.ParseSubscription(fetched.Body, s.ID)
			if err != nil {
				parseError = err.Error()
			}
			if err == nil {
				err = importer.ValidateFetchedNodes(nodes)
			}
		}
		u.post(func() {
			if !u.finishNetwork(token) {
				return
			}
			next := u.state
			next.Subscriptions = append([]model.Subscription(nil), next.Subscriptions...)
			found := false
			for i, sub := range next.Subscriptions {
				if sub.ID == s.ID {
					if sub.URL != s.URL {
						u.core.Log("订阅更新已取消：地址已更改")
						u.runNextSubscription()
						return
					}
					next.Subscriptions[i].AttemptedAt = time.Now()
					found = true
					if err == nil {
						next.Subscriptions[i].UpdatedAt = time.Now()
						next.Subscriptions[i].Quota = fetched.Quota
					}
				}
			}
			if !found {
				u.core.Log("订阅更新已取消：订阅已移除")
				u.runNextSubscription()
				return
			}
			retained := 0
			if err == nil {
				retained = len(u.state.Nodes) - u.subscriptionNodeCount(s.ID)
			}
			if retained+len(nodes) > 5000 && err == nil {
				err = fmt.Errorf("更新后将超过 5000 个节点")
				for i := range next.Subscriptions {
					if next.Subscriptions[i].ID == s.ID {
						next.Subscriptions[i].UpdatedAt = s.UpdatedAt
						next.Subscriptions[i].Quota = s.Quota
					}
				}
			}
			next.SubscriptionRecords = appendRecord(next.SubscriptionRecords, makeSubscriptionRecord(s.ID, s.Name, s.URL, trigger, started, fetched.Status, len(nodes), err, parseError))
			if err != nil {
				u.core.Log("订阅更新失败（" + s.Name + "），原节点已保留：" + err.Error())
				next.Nodes = u.state.Nodes
				if u.commit(next) {
					u.subscriptionResults[s.ID] = SubscriptionResult{Generation: token, Message: "更新失败，原节点已保留", Failed: true, Until: time.Now().Add(7 * time.Second)}
					u.invalidate()
				}
				u.runNextSubscription()
				return
			}
			// Failed/stale refreshes never need a replacement node array.
			next.Nodes = make([]model.Node, 0, retained+len(nodes))
			for _, n := range u.state.Nodes {
				if n.SubscriptionID != s.ID {
					next.Nodes = append(next.Nodes, n)
				}
			}
			next.Nodes = append(next.Nodes, nodes...)
			if len(next.Nodes) > 5000 {
				u.notice("更新后将超过 5000 个节点，原数据已保留", true)
				return
			}
			next.RepairSelection()
			if u.commit(next) {
				u.core.Log(fmt.Sprintf("订阅更新完成（%s）· %d 个节点", s.Name, len(nodes)))
				u.subscriptionResults[s.ID] = SubscriptionResult{Generation: token, Message: fmt.Sprintf("已更新 · %d 个节点", len(nodes)), Until: time.Now().Add(4 * time.Second)}
				u.invalidate()
			}
			u.runNextSubscription()
		})
	}()
}

func (u *Controller) subscriptionProxyPort() int {
	if u.status.Phase == kernel.Running {
		return u.state.Settings.HTTPPort
	}
	return 0
}

func (u *Controller) subscriptionNodeCount(id string) int {
	count := 0
	for _, n := range u.state.Nodes {
		if n.SubscriptionID == id {
			count++
		}
	}
	return count
}

func makeSubscriptionRecord(id, name, address, trigger string, start time.Time, status, count int, err error, parseError string) model.SubscriptionRecord {
	end := time.Now()
	host := ""
	if parsed, e := url.Parse(address); e == nil {
		host = parsed.Hostname()
	}
	r := model.SubscriptionRecord{ID: fmt.Sprintf("%d", start.UnixNano()), SubscriptionID: id, Name: name, Start: start, End: end, Trigger: trigger, Result: "成功", HTTP: status, NodeCount: count, ElapsedMS: max(0, end.Sub(start).Milliseconds()), Host: host, ParseError: parseError}
	if err != nil {
		r.Result = "失败"
		r.Error = err.Error()
		r.NodeCount = 0
	}
	return r
}

func newActiveRecord(id, name, address, trigger string, start time.Time) *model.SubscriptionRecord {
	r := makeSubscriptionRecord(id, name, address, trigger, start, 0, 0, nil, "")
	r.Result = "进行中"
	r.End = time.Time{}
	r.ElapsedMS = 0
	return &r
}

// Copy on write; retained history never grows without a bound.
func appendRecord(records []model.SubscriptionRecord, r model.SubscriptionRecord) []model.SubscriptionRecord {
	next := make([]model.SubscriptionRecord, 1, min(model.MaxSubscriptionRecords, len(records)+1))
	next[0] = r
	return append(next, records[:min(model.MaxSubscriptionRecords-1, len(records))]...)
}

func (u *Controller) SetPrimarySubscription(id string) {
	for _, s := range u.state.Subscriptions {
		if s.ID != id {
			continue
		}
		if s.Disabled {
			u.notice("请先启用这个订阅", false)
			return
		}
		if id == u.state.PrimarySubscriptionID {
			return
		}
		next := u.state
		next.PrimarySubscriptionID = id
		if u.status.Phase == kernel.Idle {
			for _, n := range next.Nodes {
				if n.SubscriptionID == id {
					next.SelectedID = n.ID
					break
				}
			}
		}
		if u.commit(next) {
			u.Filter(id)
			u.core.Log("已更改主用订阅")
			u.notice("已设为主用订阅", false)
		}
		return
	}
}

func (u *Controller) ToggleSubscription(id string) {
	if u.busy {
		u.notice("请等待当前订阅操作完成", false)
		return
	}
	next := u.state
	next.Subscriptions = append([]model.Subscription(nil), next.Subscriptions...)
	for i, s := range next.Subscriptions {
		if s.ID != id {
			continue
		}
		if !s.Disabled && u.status.Phase != kernel.Idle {
			for _, n := range next.Nodes {
				if n.ID == u.status.NodeID && n.SubscriptionID == id {
					u.notice("请先断开这个订阅正在使用的节点", false)
					return
				}
			}
		}
		next.Subscriptions[i].Disabled = !s.Disabled
		next.RepairSelection()
		if u.commit(next) {
			if u.probeCancel != nil {
				u.startProbe()
			}
			text := "订阅已停用"
			if s.Disabled {
				text = "订阅已启用"
			}
			u.notice(text, false)
			u.core.Log(text)
		}
		return
	}
}

func (u *Controller) deleteSubscription(id string) {
	if u.busy && u.busyID == id {
		u.modalError = "这个订阅正在更新，请稍后再删除"
		return
	}
	if u.status.Phase != kernel.Idle {
		for _, n := range u.state.Nodes {
			if n.ID == u.status.NodeID && n.SubscriptionID == id {
				u.modalError = "这个订阅有正在使用的节点，请先断开"
				return
			}
		}
	}
	next := u.state
	next.Subscriptions = nil
	next.Nodes = nil
	for _, s := range u.state.Subscriptions {
		if s.ID != id {
			next.Subscriptions = append(next.Subscriptions, s)
		}
	}
	for _, n := range u.state.Nodes {
		if n.SubscriptionID != id {
			next.Nodes = append(next.Nodes, n)
		}
	}
	next.RepairSelection()
	if u.commit(next) {
		delete(u.subscriptionAttempts, id)
		if u.filterID == id {
			u.filterID = ""
		}
		u.modal = ""
		u.notice("订阅已删除", false)
		u.core.Log("订阅已删除，所属节点已移除")
	}
}
