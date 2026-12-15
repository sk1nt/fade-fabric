// Package probe is the collector catalogue: the censuses and benches the binary
// carries, with a sha256 for each.
//
// Python's probe_text has a failure mode a static binary cannot have —
//
//	raise CollectError(f"{path} missing: the collector is the product, restore it")
//
// — because a checkout can be incomplete. go:embed makes that class of failure
// impossible: the script text is inside the executable, so the sha is the
// identity of the measurement, recorded in provenance next to the number.
package probe

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"github.com/sk1nt/fade-fabric"
)

// Probes are the shell censuses. `sh -s` reads them from stdin, so the target
// needs no deployment.
var Probes = []string{"facts", "overlay", "dpu", "tenancy"}

// Benches put load on the fabric, and each one refuses to start while a compute
// process occupies a GPU.
var Benches = []string{"nccl", "overlay", "dpu", "multitenant"}

// Text returns a collector's script. The bool is false for a name the catalogue
// does not carry, which is an argv bug, not a missing file.
func Text(kind, name string) (string, bool) {
	fs, dir := fabricfs.Probes, "probes"
	if kind == "bench" {
		fs, dir = fabricfs.Benches, "benches"
	}
	body, err := fs.ReadFile(fmt.Sprintf("%s/%s.sh", dir, name))
	if err != nil {
		return "", false
	}
	return string(body), true
}

// SHA is the collector's identity, the value provenance records as
// `collector_sha`.
func SHA(kind, name string) (string, bool) {
	body, ok := Text(kind, name)
	if !ok {
		return "", false
	}
	return hash(body), true
}

// Census is the `{kind/name: {sha256, bytes}}` map provenance records and
// `fab preflight` prints, so a pack can be compared across builds.
func Census() map[string]any {
	out := map[string]any{}
	add := func(kind, name string) {
		body, ok := Text(kind, name)
		if !ok {
			return
		}
		out[kind+"/"+name] = map[string]any{"sha256": hash(body), "bytes": len(body)}
	}
	for _, name := range Probes {
		add("probe", name)
	}
	for _, name := range Benches {
		add("bench", name)
	}
	return out
}

// TotalBytes is the embedded collector payload, the number the plan quotes as
// the cost of carrying the census inside the binary.
func TotalBytes() int {
	total := 0
	for _, name := range Probes {
		body, _ := Text("probe", name)
		total += len(body)
	}
	for _, name := range Benches {
		body, _ := Text("bench", name)
		total += len(body)
	}
	return total
}

func hash(body string) string {
	sum := sha256.Sum256([]byte(body))
	return hex.EncodeToString(sum[:])
}
