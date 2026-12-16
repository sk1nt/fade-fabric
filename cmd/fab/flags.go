package main

import "strings"

// firstPositional walks args, honoring `--flag value` pairs for names in
// valueFlags, and returns the first non-flag token (the subcommand, or the
// exec-import bundle path) with every other token in rest. The two hand-rolled
// scans in main's exec branch were this exact loop written twice.
func firstPositional(args []string, valueFlags map[string]struct{}) (string, []string) {
	first := ""
	var rest []string
	skipNext := false
	for _, a := range args {
		if skipNext {
			skipNext = false
			rest = append(rest, a)
			continue
		}
		if strings.HasPrefix(a, "--") {
			name, _, inline := strings.Cut(strings.TrimPrefix(a, "--"), "=")
			if !inline {
				if _, ok := valueFlags[name]; ok {
					skipNext = true
				}
			}
			rest = append(rest, a)
			continue
		}
		if first == "" {
			first = a
			continue
		}
		rest = append(rest, a)
	}
	return first, rest
}
