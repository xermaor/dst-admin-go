package dstConfig

const (
	// Arch32 and Arch64 are the canonical server launcher architectures.
	Arch32 = 32
	Arch64 = 64

	// Legacy bin values kept for compatibility with existing config files,
	// clients and the LuaJIT v1 endpoints.
	Bin64WithPatch     = 164
	BinLuaJITWithPatch = 200

	legacyRuntimeModeGame   = "game"
	legacyRuntimeModeLuaJIT = "luajit"
)

// PerformancePatchEnabled reports whether a legacy bin value enables the FL
// performance patch.
func PerformancePatchEnabled(bin int) bool { return bin == Bin64WithPatch || bin == BinLuaJITWithPatch }

// LegacyRuntimeModeFromBin maps a legacy cluster bin value to its old default
// Lua runtime mode. It is only used while migrating legacy configurations.
func LegacyRuntimeModeFromBin(bin int) string {
	switch bin {
	case 32, 64, 164:
		return legacyRuntimeModeGame
	case 100, 200:
		return legacyRuntimeModeLuaJIT
	default:
		return ""
	}
}

// ArchFromBin derives the canonical architecture from a legacy bin value.
func ArchFromBin(bin int) int {
	if bin == 0 || bin == Arch32 {
		return Arch32
	}
	return Arch64
}

// LegacyBin returns the compatibility bin value for the canonical launch
// settings.
func LegacyBin(arch int, flPatchEnabled bool) int {
	if arch == Arch32 {
		return Arch32
	}
	if flPatchEnabled {
		return Bin64WithPatch
	}
	return Arch64
}

// LaunchArch returns the canonical launch architecture.
func (c DstConfig) LaunchArch() int {
	if c.Arch == Arch32 {
		return Arch32
	}
	return Arch64
}

// PatchEnabled reports whether the FL performance patch is enabled.
func (c DstConfig) PatchEnabled() bool {
	return c.LaunchArch() == Arch64 && c.FlPatchEnabled
}

// NormalizeLaunchConfig keeps ARCH, FL patch and the compatibility bin field
// consistent. Callers that still only set the legacy Bin field are supported.
func (c *DstConfig) NormalizeLaunchConfig() {
	if c.Arch != Arch32 && c.Arch != Arch64 {
		c.Arch = ArchFromBin(c.Bin)
	}
	if c.Arch == Arch32 {
		c.FlPatchEnabled = false
	}
	c.Bin = LegacyBin(c.Arch, c.FlPatchEnabled)
}

// BaseBin preserves the legacy bin mapping used by older callers.
func BaseBin(bin int) int {
	switch bin {
	case Bin64WithPatch:
		return 64
	case BinLuaJITWithPatch:
		return 100
	default:
		return bin
	}
}
