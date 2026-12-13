package network

import (
	"context"
	"errors"
	"os"
	"testing"
)

func TestStoppedTUNRetryKeepsExactSession(t *testing.T) {
	ctx := context.Background()
	base := t.TempDir()
	owner := NewTUN(base, nil)
	work, err := os.MkdirTemp(base, "tun-session-")
	if err != nil {
		t.Fatal(err)
	}
	started, err := currentProcessStarted()
	if err != nil {
		t.Fatal(err)
	}
	lease := tunLease{PID: os.Getpid(), Started: started, SessionDir: work, AdapterName: tunAdapterName(base), AdapterGUID: "{023ee841-99eb-477d-8b88-ce8c97f18852}"}
	save := func(l tunLease) {
		t.Helper()
		if err := saveTunLease(base, l); err != nil {
			t.Fatal(err)
		}
	}
	save(lease)
	calls := 0
	busy := errors.New("still present")
	owner.session = &tunSession{done: make(chan struct{}), lease: lease, dir: work, release: func() {}, removeAdapter: func(_ context.Context, name, id string) error {
		if name != lease.AdapterName || id != lease.AdapterGUID {
			t.Fatal("lost adapter identity")
		}
		calls++
		if calls == 1 {
			return busy
		}
		return nil
	}}
	if owner.Recover(ctx) == nil || calls != 0 {
		t.Fatal("recovered active bridge")
	}
	close(owner.session.done)
	if err := owner.Stop(ctx); !errors.Is(err, busy) {
		t.Fatal(err)
	}
	if NewTUN(base, nil).Recover(ctx) == nil {
		t.Fatal("new owner accepted active PID")
	}
	for _, change := range []func(*tunLease){
		func(l *tunLease) { l.Started++ }, func(l *tunLease) { l.PID++ },
		func(l *tunLease) { l.AdapterGUID = "{023ee841-99eb-477d-8b88-ce8c97f18853}" },
		func(l *tunLease) { l.AdapterGUID = "" },
		func(l *tunLease) { l.AdapterName += "-other" }, func(l *tunLease) { l.SessionDir += "-other" },
	} {
		other := lease
		change(&other)
		save(other)
		if removeMatchingTunLease(base, lease) == nil {
			t.Fatal("removed a replacement journal")
		}
		if owner.Recover(ctx) == nil || calls != 1 {
			t.Fatal("touched a different session")
		}
		if got, err := readTunLease(base); err != nil || got != other {
			t.Fatal("replaced journal lost")
		}
		if _, err := os.Stat(work); err != nil {
			t.Fatal(err)
		}
	}
	save(lease)
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if !errors.Is(owner.Recover(canceled), context.Canceled) || calls != 1 {
		t.Fatal("ignored cancellation")
	}
	if err := owner.Recover(ctx); err != nil || calls != 2 || owner.session != nil {
		t.Fatal(err, calls)
	}
	for _, path := range []string{work, tunLeasePath(base)} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatal("unreleased session", err)
		}
	}
	if err := owner.Recover(ctx); err != nil || calls != 2 {
		t.Fatal("not idempotent", err)
	}
}

func TestTUNFailedIdentityWriteDoesNotLoseObservedGUID(t *testing.T) {
	base := t.TempDir()
	work, err := os.MkdirTemp(base, "tun-session-")
	if err != nil {
		t.Fatal(err)
	}
	started, err := currentProcessStarted()
	if err != nil {
		t.Fatal(err)
	}
	lease := tunLease{PID: os.Getpid(), Started: started, AdapterName: tunAdapterName(base), SessionDir: work}
	if err = saveTunLease(base, lease); err != nil {
		t.Fatal(err)
	}
	lease.AdapterGUID = "{023ee841-99eb-477d-8b88-ce8c97f18852}"
	owner := NewTUN(base, nil)
	observed := ""
	owner.session = &tunSession{lease: lease, dir: work, guidWriteFailed: true, done: make(chan struct{}), release: func() {}, removeAdapter: func(_ context.Context, _ string, id string) error { observed = id; return nil }}
	close(owner.session.done)
	if err = owner.Stop(context.Background()); err != nil || observed != lease.AdapterGUID {
		t.Fatal(err, observed)
	}
	if _, err = os.Stat(tunLeasePath(base)); !os.IsNotExist(err) {
		t.Fatal("initial journal not removed")
	}
}

func TestTUNUntrustedJournalPreserved(t *testing.T) {
	base := t.TempDir()
	for _, input := range []string{"{}", `{"pid":1,"started":1,"adapterName":"a","sessionDir":"b"} {}`, string(make([]byte, 65537))} {
		if err := os.WriteFile(tunLeasePath(base), []byte(input), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := readTunLease(base); err == nil {
			t.Fatal("accepted incomplete or trailing record")
		}
		if err := removeMatchingTunLease(base, tunLease{}); err == nil {
			t.Fatal("bad journal accepted")
		}
		if b, err := os.ReadFile(tunLeasePath(base)); err != nil || string(b) != input {
			t.Fatal("corrupt journal changed")
		}
	}
}
