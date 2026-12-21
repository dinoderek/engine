package control

import (
	"encoding/json"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func balanceService(t *testing.T) Service {
	t.Helper()
	s := service(t)
	s.BalanceDefaults = func() (BalanceDefaults, error) {
		return BalanceDefaults{Backends: map[string]int{"claude": 3, "codex": 3}, Default: "claude"}, nil
	}
	return s
}

func TestBalanceLayersExpireAgainstTheLatestFixedWeights(t *testing.T) {
	t.Parallel()
	s := balanceService(t)
	now := s.now()
	s.Now = func() time.Time { return now }
	show := func() *BackendBalance {
		return call(t, s, op, Request{Op: "balance-show"}).Balance
	}
	if b := show(); b.FixedSource != "hosts.toml" || b.Effective["claude"] != 1 || b.Version != 1 {
		t.Fatalf("initial balance = %+v", b)
	}
	codex := map[string]int{"codex": 1}
	req := Request{Op: "balance-change", Version: 1, Key: "override",
		Balance: &BalanceChange{Mode: "temporary", Hours: 12, Weights: codex}}
	first := call(t, s, op, req).Balance
	now = now.Add(time.Hour)
	if replay := call(t, s, op, req).Balance; !replay.Temporary.ExpiresAt.Equal(first.Temporary.ExpiresAt) || replay.Version != 2 {
		t.Fatalf("replay extended or rewrote override: %+v", replay)
	}
	update := Request{Op: "balance-change", Version: 1, Balance: &BalanceChange{Mode: "fixed", Weights: map[string]int{"claude": 2, "codex": 1}}}
	reject(t, s, op, update, 409)
	update.Version = 2
	if b := call(t, s, op, update).Balance; b.FixedSource != "server" || b.Fixed["claude"] != 2 || b.Effective["claude"] != 0 {
		t.Fatalf("fixed write displaced an active override: %+v", b)
	}
	now = first.Temporary.ExpiresAt
	if b := show(); b.Temporary != nil || b.Effective["claude"] != 2 || b.Version != 3 {
		t.Fatalf("balance at expiry = %+v", b)
	}
	if b := call(t, s, op, Request{Op: "balance-change", Balance: &BalanceChange{Mode: "reset"}}).Balance; b.Effective["claude"] != 1 {
		t.Fatalf("reset = %+v", b)
	}
}

func TestBalancePersistsAndCanBeCleared(t *testing.T) {
	t.Parallel()
	s := balanceService(t)
	path := filepath.Join(t.TempDir(), "control.db")
	open := func() *Store {
		t.Helper()
		st, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = st.Close() })
		return st
	}
	s.Store = open()
	call(t, s, op, Request{Op: "balance-change", Balance: &BalanceChange{Mode: "temporary", Hours: 12, Weights: map[string]int{"codex": 1}}})
	if err := s.Store.Close(); err != nil {
		t.Fatal(err)
	}
	s.Store = open()
	if b := call(t, s, op, Request{Op: "balance-show"}).Balance; b.Temporary == nil || b.Effective["codex"] != 1 {
		t.Fatalf("reopened balance = %+v", b)
	}
	if b := call(t, s, op, Request{Op: "balance-change", Balance: &BalanceChange{Mode: "clear"}}).Balance; b.Temporary != nil || b.Effective["claude"] != 1 {
		t.Fatalf("cleared balance = %+v", b)
	}
}

func TestBalanceRefusesInvalidChangesAndWorkerAccess(t *testing.T) {
	t.Parallel()
	s := balanceService(t)
	weights := map[string]int{"codex": 1}
	for _, change := range []*BalanceChange{
		nil, {Mode: "other"}, {Mode: "fixed"}, {Mode: "fixed", Weights: map[string]int{"codex": 0}},
		{Mode: "fixed", Weights: map[string]int{"missing": 1}}, {Mode: "fixed", Weights: map[string]int{"codex": -1}},
		{Mode: "temporary", Weights: weights}, {Mode: "temporary", Weights: weights, Hours: MaxBalanceHours + 1},
		{Mode: "fixed", Weights: weights, Hours: 12}, {Mode: "clear", Weights: weights},
	} {
		reject(t, s, op, Request{Op: "balance-change", Balance: change}, 400)
	}
	reject(t, s, op, Request{Op: "balance-show", Balance: &BalanceChange{Mode: "clear"}}, 400)
	_, worker, _ := running(t, s)
	reject(t, s, worker, Request{Op: "balance-show"}, 403)
	reject(t, s, worker, Request{Op: "balance-change", Balance: &BalanceChange{Mode: "clear"}}, 403)
}

func TestRemovingAZeroWeightBackendKeepsStoredLayersActive(t *testing.T) {
	t.Parallel()
	s := balanceService(t)
	weights := map[string]int{"claude": 0, "codex": 1}
	for _, c := range []BalanceChange{{Mode: "fixed", Weights: weights}, {Mode: "temporary", Weights: weights, Hours: 12}} {
		call(t, s, op, Request{Op: "balance-change", Balance: &c})
	}
	s.BalanceDefaults = func() (BalanceDefaults, error) {
		return BalanceDefaults{Backends: map[string]int{"codex": 3}, Default: "codex"}, nil
	}
	got := call(t, s, op, Request{Op: "balance-show"}).Balance
	if got.FixedSource != "server" || got.Temporary == nil || got.Effective["codex"] != 1 {
		t.Fatalf("removing an excluded backend displaced the balance: %+v", got)
	}
}

func TestUnavailableBalanceLayersStayVisibleAndCanBeCleared(t *testing.T) {
	t.Parallel()
	s := balanceService(t)
	weights := map[string]int{"codex": 1}
	for _, c := range []BalanceChange{{Mode: "fixed", Weights: weights}, {Mode: "temporary", Weights: weights, Hours: 12}} {
		call(t, s, op, Request{Op: "balance-change", Balance: &c})
	}
	configured := s.BalanceDefaults
	s.BalanceDefaults = func() (BalanceDefaults, error) {
		return BalanceDefaults{Backends: map[string]int{"claude": 3}, Default: "claude"}, nil
	}
	got := call(t, s, op, Request{Op: "balance-show"}).Balance
	if got.FixedSource != "server" || got.Temporary == nil || got.FixedUnavailable == "" ||
		got.TemporaryUnavailable == "" || got.EffectiveSource != "hosts.toml" || got.Effective["claude"] != 1 {
		t.Fatalf("unavailable balance layers: %+v", got)
	}
	for _, mode := range []string{"clear", "reset"} {
		call(t, s, op, Request{Op: "balance-change", Balance: &BalanceChange{Mode: mode}})
	}
	s.BalanceDefaults = configured
	got = call(t, s, op, Request{Op: "balance-show"}).Balance
	if got.FixedSource != "hosts.toml" || got.Temporary != nil || got.Effective["claude"] != 1 {
		t.Fatalf("cleared layers reappeared: %+v", got)
	}
}

func TestBalanceWeightsRoundTripExactlyForBrowsers(t *testing.T) {
	t.Parallel()
	want := int(^uint(0)>>1) - 2
	decimal := strconv.Itoa(want)
	b := BalanceWeights{"codex": want}
	encoded, err := json.Marshal(b)
	if err != nil || string(encoded) != `{"codex":"`+decimal+`"}` {
		t.Fatalf("encoded weights = %s, %v", encoded, err)
	}
	for _, value := range []string{decimal, `"` + decimal + `"`} {
		var got BalanceWeights
		if err := json.Unmarshal([]byte(`{"codex":`+value+`}`), &got); err != nil || got["codex"] != want {
			t.Fatalf("decoded weights = %v, %v, want %d", got, err, want)
		}
	}
}
