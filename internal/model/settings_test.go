package model

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSettingsIgnoreRemovedDesktopWidgetFields(t *testing.T) {
	s := Default().Settings
	if err := json.Unmarshal([]byte(`{"socksPort":18080,"httpPort":18081,"routingMode":"global","closeToTray":true,"backupNodeIds":["backup-a"],"floatingEnabled":true,"floatingPosition":{"x":-1200,"y":640}}`), &s); err != nil {
		t.Fatal(err)
	}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	if s.SOCKSPort != 18080 || s.HTTPPort != 18081 || s.Route() != "global" || !s.CloseToTray || len(s.BackupNodeIDs) != 1 || s.BackupNodeIDs[0] != "backup-a" || s.SystemProxy || s.TUN {
		t.Fatal("legacy fields changed active settings")
	}
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "floating") {
		t.Fatal("removed fields were persisted again")
	}
}

func TestOldSettingsUseCompatibleBehaviorDefaults(t *testing.T) {
	s := Default().Settings
	if err := json.Unmarshal([]byte(`{"socksPort":17890,"httpPort":17891}`), &s); err != nil {
		t.Fatal(err)
	}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	if s.Route() != "rule" || s.DNSServer() != "223.5.5.5" || s.RetentionDays() != 7 || s.AutoStart || s.SystemProxy || s.TUN {
		t.Fatal("old settings altered network or startup")
	}
}

func TestDNSAcceptsExplicitResolversAndRejectsMalformedValues(t *testing.T) {
	for _, value := range []string{"223.5.5.5", "2001:4860:4860::8888", "[2001:4860:4860::8888]:53", "127.0.0.1:5353", "https://dns.google/dns-query", "tcp://1.1.1.1:53"} {
		if err := ValidateDNS(value); err != nil {
			t.Fatalf("%q: %v", value, err)
		}
	}
	for _, value := range []string{"", "hello", "1.1.1.1:0", "1.1.1.1:99999", "https://user:pass@dns.google/dns-query", "https://", "https://dns.google/\ncmd", "file://example.com/test"} {
		if err := ValidateDNS(value); err == nil {
			t.Fatalf("malformed DNS %q accepted", value)
		}
	}
}

func TestSettingsRejectOverlongDuplicateBackupsAndUnsupportedMappings(t *testing.T) {
	for _, ids := range [][]string{{"a", "a"}, {""}, {"1", "2", "3", "4", "5", "6"}} {
		s := Default().Settings
		s.BackupNodeIDs = ids
		if s.Validate() == nil {
			t.Fatal("invalid backups accepted")
		}
	}
	s := Default().Settings
	s.CoreMap = map[string]string{"VLESS": "sing-box"}
	if s.Validate() == nil {
		t.Fatal("unsupported core falsely accepted")
	}
	copy := s.Copy()
	copy.CoreMap["VLESS"] = "xray"
	if s.CoreMap["VLESS"] != "sing-box" {
		t.Fatal("dialog mutated original map")
	}
}

func TestRepairBackupsKeepsSelectedIntentAndRemovesOnlyUnavailableIDs(t *testing.T) {
	s := Default()
	s.Nodes = []Node{{ID: "one"}, {ID: "two", SubscriptionID: "disabled"}, {ID: "three", SubscriptionID: "enabled"}}
	s.Subscriptions = []Subscription{{ID: "disabled", Disabled: true}, {ID: "enabled"}}
	s.SelectedID = "one"
	s.Settings.BackupNodeIDs = []string{"missing", "one", "two", "three"}
	previous := s.Settings.BackupNodeIDs
	s.RepairSelection()
	if len(s.Settings.BackupNodeIDs) != 2 || s.Settings.BackupNodeIDs[0] != "one" || s.Settings.BackupNodeIDs[1] != "three" {
		t.Fatal("backup order/current-node intent lost")
	}
	if previous[0] != "missing" || len(previous) != 4 {
		t.Fatal("repair mutated published settings slice")
	}
}
