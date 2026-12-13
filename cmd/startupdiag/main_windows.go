// startupdiag reads startup metadata only. It never saves account state or
// prints node identities, credentials, server addresses or subscription URLs.
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/windows"
	"rain/internal/store"
)

func main() {
	base, _ := os.UserConfigDir()
	dir := flag.String("data-dir", filepath.Join(base, "Rain"), "read-only data directory")
	out := flag.String("output", "", "safe metadata report path")
	flag.Parse()
	report := map[string]any{"at": time.Now(), "pid": os.Getpid(), "data_dir": *dir, "appdata": os.Getenv("APPDATA"), "elevated": windows.GetCurrentProcessToken().IsElevated()}
	for _, name := range []string{"state.json", "appearance.json"} {
		item := map[string]any{}
		path := filepath.Join(*dir, name)
		info, err := os.Stat(path)
		if err != nil {
			item["stat_error"] = err.Error()
		} else {
			item["size"] = info.Size()
			item["modified"] = info.ModTime()
		}
		b, err := os.ReadFile(path)
		if err != nil {
			item["read_error"] = err.Error()
		} else {
			sum := sha256.Sum256(b)
			item["sha256"] = hex.EncodeToString(sum[:])
		}
		report[name] = item
	}
	s, err := store.Load(*dir)
	if err != nil {
		report["load_error"] = err.Error()
	} else {
		report["nodes"] = len(s.Nodes)
		report["subscriptions"] = len(s.Subscriptions)
	}
	b, _ := json.MarshalIndent(report, "", "  ")
	if *out != "" {
		if err := os.WriteFile(*out, b, 0600); err != nil {
			os.Stderr.WriteString(err.Error())
			os.Exit(1)
		}
	} else {
		os.Stdout.Write(b)
	}
}
