// Package fabricfs is the embedded collector tree, and it lives at the module
// root for one mechanical reason: `go:embed` patterns are relative to the
// package directory, and probes/ and benches/ are at the root.
//
// probes/*.sh and benches/*.sh are the product: the measurement that reads a
// box the control plane has not been installed onto. Carrying them in the
// binary is what makes `fab` a single file you can drop on a jump box, and it
// removes the failure class Python's probe_text has:
//
//	raise CollectError(f"{path} missing: the collector is the product, restore it")
//
// The API consumers use is internal/probe, which reads these two file systems
// and reports a sha256 per collector.
package fabricfs

import "embed"

// Probes are the read-only censuses. Each answers with one JSON document, and
// every skip carries a reason, so the binary carries the script and the target
// needs no deployment: it rides in on stdin (`sh -s`).
//
//go:embed probes/*.sh
var Probes embed.FS

// Benches put load on the fabric. They are embedded for the same reason, and
// each one refuses to start while a GPU is occupied until the operator says
// otherwise (`FABRIC_I_KNOW_LOAD_IS_SHARED=1`).
//
//go:embed benches/*.sh
var Benches embed.FS
