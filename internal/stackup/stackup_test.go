package stackup

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRecordReadRoundTrip(t *testing.T) {
	dir := t.TempDir()
	ledger := filepath.Join(dir, "stackup.jsonl")
	version := "1.0"
	if _, err := Record(ledger, "n1", "kernel", "start", nil, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := Record(ledger, "n1", "kernel", "complete", &version, "flash ok"); err != nil {
		t.Fatal(err)
	}
	events := ReadEvents(ledger)
	if len(events) != 2 {
		t.Fatalf("got %d events", len(events))
	}
	if events[0].Event != "start" || events[1].Event != "complete" {
		t.Fatalf("order lost: %v %v", events[0], events[1])
	}
	if events[1].Version == nil || *events[1].Version != "1.0" {
		t.Fatalf("version lost: %v", events[1])
	}
}

func TestLedgerLineIsPythonShaped(t *testing.T) {
	dir := t.TempDir()
	ledger := filepath.Join(dir, "stackup.jsonl")
	Record(ledger, "n1", "kernel", "start", nil, "")
	raw, _ := os.ReadFile(ledger)
	// Python json.dumps(entry, sort_keys=True): sorted keys, ", " and ": " separators.
	if !strings.HasPrefix(string(raw), `{"at": "`) {
		t.Fatalf("line not python-shaped: %q", raw)
	}
	if !strings.Contains(string(raw), `"component": "kernel"`) {
		t.Fatalf("line not python-shaped: %q", raw)
	}
	order := []string{`"at":`, `"component":`, `"event":`, `"note":`, `"target":`}
	prev := -1
	for _, key := range order {
		i := strings.Index(string(raw), key)
		if i < prev {
			t.Fatalf("keys not sorted: %q", raw)
		}
		prev = i
	}
}

func TestUnknownEventRefused(t *testing.T) {
	if _, err := Record(filepath.Join(t.TempDir(), "l.jsonl"), "n1", "kernel", "reboot", nil, ""); err == nil {
		t.Fatal("accepted an unknown event")
	}
}

func TestTornLineSkipped(t *testing.T) {
	dir := t.TempDir()
	ledger := filepath.Join(dir, "stackup.jsonl")
	Record(ledger, "n1", "kernel", "start", nil, "")
	os.WriteFile(ledger, append(mustRead(t, ledger), []byte("{\"target\": \"n1\", \"comp")...), 0o644)
	events := ReadEvents(ledger)
	if len(events) != 1 || events[0].Component != "kernel" {
		t.Fatalf("torn line not skipped: %v", events)
	}
}

func TestJudgeWalksToAdmitted(t *testing.T) {
	dir := t.TempDir()
	ledger := filepath.Join(dir, "stackup.jsonl")
	stack := []string{"kernel", "bios_ifwi"}
	if Judge(nil, stack, nil, "", DefaultStallS, "").Phase != "pending" {
		t.Fatal("empty ledger is not pending")
	}
	Record(ledger, "n1", "kernel", "start", nil, "")
	events := ReadEvents(ledger)
	if Judge(events, stack, nil, "", DefaultStallS, "").Phase != "upgrading" {
		t.Fatal("started is not upgrading")
	}
	for _, c := range stack {
		v := "1.0"
		Record(ledger, "n1", c, "start", nil, "")
		Record(ledger, "n1", c, "complete", &v, "")
	}
	events = ReadEvents(ledger)
	if Judge(events, stack, nil, "fail", DefaultStallS, "").Phase != "upgraded" {
		t.Fatal("complete without verify is not upgraded")
	}
	if Judge(events, stack, nil, "pass", DefaultStallS, "").Phase != "verified" {
		t.Fatal("complete with verify is not verified")
	}
	Record(ledger, "n1", "kernel", "admit", nil, "")
	events = ReadEvents(ledger)
	if Judge(events, stack, nil, "pass", DefaultStallS, "").Phase != "admitted" {
		t.Fatal("admit event is not admitted")
	}
}

func TestOffSetQuarantines(t *testing.T) {
	dir := t.TempDir()
	ledger := filepath.Join(dir, "stackup.jsonl")
	stack := []string{"kernel"}
	v := "1.0"
	Record(ledger, "n1", "kernel", "complete", &v, "")
	Record(ledger, "n1", "kernel", "admit", nil, "")
	row := Judge(ReadEvents(ledger), stack, []string{"penso_nic_fw"}, "pass", DefaultStallS, "")
	if row.Phase != "quarantined" || !strings.Contains(row.Reason, "penso_nic_fw") {
		t.Fatalf("off-set did not quarantine: %+v", row)
	}
}

func TestFailedUpdateQuarantines(t *testing.T) {
	dir := t.TempDir()
	ledger := filepath.Join(dir, "stackup.jsonl")
	Record(ledger, "n1", "bios_ifwi", "start", nil, "")
	Record(ledger, "n1", "bios_ifwi", "fail", nil, "flash rc=1")
	row := Judge(ReadEvents(ledger), []string{"bios_ifwi"}, nil, "", DefaultStallS, "")
	if row.Phase != "quarantined" || !strings.Contains(row.Reason, "bios_ifwi") {
		t.Fatalf("fail did not quarantine: %+v", row)
	}
}

func TestSixtyMinuteUpdateJudgedByLiveness(t *testing.T) {
	dir := t.TempDir()
	ledger := filepath.Join(dir, "stackup.jsonl")
	Record(ledger, "n1", "bios_ifwi", "start", nil, "")
	events := ReadEvents(ledger)
	now := events[0].At
	if len(Stalled(events, DefaultStallS, now)) != 0 {
		t.Fatal("a fresh start is not stalled")
	}
	later := "2030-01-01T00:00:00Z"
	stalled := Stalled(events, DefaultStallS, later)
	if len(stalled) != 1 || stalled[0] != "bios_ifwi" {
		t.Fatalf("stalled %v", stalled)
	}
	row := Judge(events, []string{"bios_ifwi"}, nil, "", DefaultStallS, later)
	if row.Phase != "upgrading" || len(row.Stalled) != 1 {
		t.Fatalf("stalled update moved phase: %+v", row)
	}
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestQuarantinePullsNodeOut(t *testing.T) {
	dir := t.TempDir()
	ledger := filepath.Join(dir, "stackup.jsonl")
	if _, err := Quarantine(ledger, "n1", "host-gpu", "Xid 79: fallen off the bus"); err != nil {
		t.Fatal(err)
	}
	events := ReadEvents(ledger)
	verdict := Judge(events, StackComponents, nil, "pass", DefaultStallS, "")
	if verdict.Phase != "quarantined" {
		t.Fatalf("phase %q, want quarantined", verdict.Phase)
	}
	if !strings.Contains(verdict.Reason, "host-gpu") {
		t.Fatalf("reason does not name the component: %q", verdict.Reason)
	}
}

// TestLifecycleUpgradedQuarantinedAdmitted walks the full stack-set lifecycle: a node
// completes and is upgraded, an incident quarantines it, recovery plus verify plus an
// explicit admit returns it to the scheduler.
func TestLifecycleUpgradedQuarantinedAdmitted(t *testing.T) {
	dir := t.TempDir()
	ledger := filepath.Join(dir, "stackup.jsonl")
	version := "1.0"
	for _, c := range StackComponents {
		if _, err := Record(ledger, "n1", c, "complete", &version, ""); err != nil {
			t.Fatal(err)
		}
	}
	// Complete, verify not passed: upgraded.
	if v := Judge(ReadEvents(ledger), StackComponents, nil, "", DefaultStallS, ""); v.Phase != "upgraded" {
		t.Fatalf("phase %q, want upgraded", v.Phase)
	}
	// An incident quarantines it.
	Quarantine(ledger, "n1", "host-gpu", "throttle")
	if v := Judge(ReadEvents(ledger), StackComponents, nil, "pass", DefaultStallS, ""); v.Phase != "quarantined" {
		t.Fatalf("phase %q, want quarantined", v.Phase)
	}
	// Recovery: complete the failed component again, verify passes, explicit admit.
	if _, err := Record(ledger, "n1", "host-gpu", "complete", &version, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := Record(ledger, "n1", "host-gpu", "admit", nil, ""); err != nil {
		t.Fatal(err)
	}
	v := Judge(ReadEvents(ledger), StackComponents, nil, "pass", DefaultStallS, "")
	if v.Phase != "admitted" {
		t.Fatalf("phase %q, want admitted", v.Phase)
	}
}
