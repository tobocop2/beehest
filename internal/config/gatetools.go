package config

import "slices"

// effectiveGateProgram is the sorted owner gate_program joined with every file that the gate tools read, whatever the gate commands say. An empty owner list stays empty.
func effectiveGateProgram(raw rawProject) []string {
	if len(raw.GateProgram) == 0 {
		return nil
	}

	names := slices.Concat(raw.GateProgram, secretScanFiles(), makeFiles(), golangciFiles())

	slices.Sort(names)

	return slices.Compact(names)
}

// defaultNamesAgainst refuses a name that the gate tools add when an owner entry names it as a folder or a test_paths glob can match it.
func defaultNamesAgainst(raw rawProject, program []string) error {
	for _, name := range program {
		if slices.Contains(raw.GateProgram, name) {
			continue
		}

		if err := defaultNameAgainst(raw, name); err != nil {
			return err
		}
	}

	return nil
}

// defaultNameAgainst refuses one added name that an owner entry repeats as a folder or that a test_paths glob matches.
func defaultNameAgainst(raw rawProject, name string) error {
	for _, entry := range raw.GateProgram {
		if gateProgramPair(raw.At, entry, name) != nil {
			return refuseAt(raw.At, "The gate tools read the file %q, so it joins `gate_program`, and `gate_program` entry %q names it as a directory or a path inside it. Remove the entry or fix its path.", name, entry)
		}
	}

	for _, glob := range raw.TestPaths {
		if gateProgramOverlaps(name, glob) {
			return refuseAt(raw.At, "The gate tools read %q, so it joins `gate_program`, and `test_paths` entry %q matches it. A new test file would count as a change of the gate program. Narrow the glob.", name, glob)
		}
	}

	return nil
}

// secretScanFiles are the files at the root that the secret scan of the engine reads: the ignore file of gitleaks 8.30.1, and its config.
// Once .gitleaks.toml exists, gitleaks reads the first of `.gitleaks.<ext>` in the extension order of viper v1.19.0, and only json comes before toml.
func secretScanFiles() []string {
	return []string{".gitleaks.json", ".gitleaks.toml", ".gitleaksignore"}
}

// makeFiles are the makefile names that make and gmake read when no option names one, in the order of the GNU make manual.
func makeFiles() []string {
	return []string{"GNUmakefile", "makefile", "Makefile"}
}

// golangciFiles are the config names that golangci-lint v2.15.0 reads when no option names one: every extension of viper v1.12.0.
func golangciFiles() []string {
	return []string{
		".golangci.json", ".golangci.toml", ".golangci.yaml", ".golangci.yml", ".golangci.properties", ".golangci.props",
		".golangci.prop", ".golangci.hcl", ".golangci.tfvars", ".golangci.dotenv", ".golangci.env", ".golangci.ini",
	}
}
