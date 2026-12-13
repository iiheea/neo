package kernel

import (
	"regexp"
	"strings"
)

var kernelLogANSI = regexp.MustCompile("\\x1b\\[[0-?]*[ -/]*[@-~]")
var xrayLogTime = regexp.MustCompile("^\\d{4}/\\d{2}/\\d{2}\\s+\\d{2}:\\d{2}:\\d{2}(?:\\.\\d+)?\\s+")
var singBoxLogTime = regexp.MustCompile("^[+-]\\d{4}\\s+\\d{4}-\\d{2}-\\d{2}\\s+\\d{2}:\\d{2}:\\d{2}(?:\\.\\d+)?\\s+")
var xrayLogID = regexp.MustCompile("^(\\[(?:Warning|Error|Info|Debug)\\])\\s+\\[\\d+\\]\\s*")
var singBoxLogID = regexp.MustCompile("^((?:TRACE|DEBUG|INFO|WARN|ERROR|FATAL|PANIC)\\s+)\\[\\d+\\s+[^\\]]+\\]\\s*")

// The UI owns the timestamp column. Strip terminal colors and temporary IDs
// before redaction so equal kernel faults share a readable, bounded row.
func normalizeKernelLog(text string) (string, bool) {
	if strings.ContainsRune(text, '\x1b') {
		text = kernelLogANSI.ReplaceAllString(text, "")
	}
	prefix := ""
	body := text
	if strings.HasPrefix(body, "[TUN] ") {
		prefix, body = "[TUN] ", strings.TrimPrefix(body, "[TUN] ")
	}
	if xrayLogTime.MatchString(body) {
		body = xrayLogTime.ReplaceAllString(body, "")
		body = xrayLogID.ReplaceAllString(body, "$1 ")
		return prefix + body, !strings.HasPrefix(body, "[Error]")
	}
	if singBoxLogTime.MatchString(body) {
		body = singBoxLogTime.ReplaceAllString(body, "")
		body = singBoxLogID.ReplaceAllString(body, "$1")
		return prefix + body, !strings.HasPrefix(body, "ERROR") && !strings.HasPrefix(body, "FATAL") && !strings.HasPrefix(body, "PANIC")
	}
	return text, false
}

// These are normal teardown noise, not failed connection attempts. Keep
// unexpected EOF, dial/DNS/TLS errors and timeouts, even from the same hosts.
func ignoreRoutineKernelLog(text string) bool {
	body := strings.TrimPrefix(text, "[TUN] ")
	if strings.HasPrefix(body, "DEBUG ") || strings.HasPrefix(body, "TRACE ") || strings.HasPrefix(body, "[Debug] ") {
		return true
	}
	if strings.HasPrefix(text, "[TUN] ") &&
		(strings.HasPrefix(body, "ERROR connection: connection download closed: close tcp ") || strings.HasPrefix(body, "ERROR connection: connection upload closed: close tcp ")) &&
		(strings.HasSuffix(body, ": endpoint not connected") || strings.HasSuffix(body, ": use of closed network connection")) {
		return true
	}
	if strings.HasPrefix(body, "[Warning] proxy/http: failed to read response from ") {
		for _, host := range []string{"ipv6.msftconnecttest.com", "ipv6.msftncsi.com", "www.msftconnecttest.com"} {
			if strings.Contains(body, "from "+host+" > ") &&
				(strings.HasSuffix(body, " > io: closed pipe") || strings.HasSuffix(body, " > io: read/write on closed pipe") || strings.HasSuffix(body, " > context canceled")) {
				return true
			}
		}
	}
	return strings.TrimSpace(text) == ""
}

// Source: Neo.App/Services/LogBus.cs _repeatMilestones. Repeated warnings
// do not wake the whole UI or enqueue disk writes for every network request.
func logRepeatMilestone(count uint64) bool {
	switch count {
	case 2, 5, 10, 50, 100, 500, 1000, 5000, 10000:
		return true
	}
	return false
}

func (m *Manager) flushLogAggregateLocked(index int) {
	record := m.logRing[index]
	if m.persistence != nil && m.logRepeatable[index] && record.Count > m.logQueuedCounts[index] {
		m.persistence.enqueue(record)
		m.logQueuedCounts[index] = record.Count
	}
}
