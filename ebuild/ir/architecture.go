package ir

import "fmt"

// GentooArchitecture maps unambiguous Go targets to Gentoo architecture names.
// Gentoo names are accepted as well for explicit install guards.
func GentooArchitecture(arch string) (string, error) {
	switch arch {
	case "386", "x86":
		return "x86", nil
	case "loong64", "loong":
		return "loong", nil
	case "riscv64", "riscv":
		return "riscv", nil
	case "s390x", "s390":
		return "s390", nil
	case "amd64", "arm", "arm64":
		return arch, nil
	default:
		return "", fmt.Errorf("unsupported or ambiguous architecture %q", arch)
	}
}
