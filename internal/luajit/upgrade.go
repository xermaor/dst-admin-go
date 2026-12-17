package luajit

import "dst-admin-go/internal/luajit/launcher"

// EnsureManagedLauncher upgrades launcher scripts written by older panel
// versions in place. Older scripts only exported LD_LIBRARY_PATH and never
// loaded libInjector.so, so LuaJIT2 was not active and worlds started with the
// slower stock Lua VM. It also migrates the injector stub from the legacy
// <root>/lib64 location to <root>/bin64/lib64.
func EnsureManagedLauncher(root string) (bool, error) {
	return launcher.EnsureManaged(root)
}
