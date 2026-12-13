package importer

import (
	"rain/internal/model"
	"testing"
)

func TestFetchedPlaceholderCannotReplaceWorkingCatalog(t *testing.T) {
	for _, nodes := range [][]model.Node{
		{{Name: "old", Server: "127.0.0.1"}},
		{{Server: "localhost"}, {Server: "::1"}},
		{{Name: "请去官网获取新订阅", Server: "192.0.2.1"}},
	} {
		if ValidateFetchedNodes(nodes) == nil {
			t.Fatal("placeholder accepted", nodes)
		}
	}
	if err := ValidateFetchedNodes([]model.Node{{Server: "192.0.2.1"}, {Server: "127.0.0.1"}}); err != nil {
		t.Fatal("mixed legitimate catalog rejected", err)
	}
	if _, err := Parse("socks5://127.0.0.1:1080#manual", ""); err != nil {
		t.Fatal("manual loopback node was prohibited", err)
	}
}
