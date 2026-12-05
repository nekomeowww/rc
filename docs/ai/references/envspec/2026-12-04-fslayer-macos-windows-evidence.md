# fslayer Capture on macOS and Windows

This note records whether enva's `fslayer` snapshot and diff, which today run
only on Linux, can capture what a recorded command wrote on macOS and Windows.
See the [environments design](2026-12-04-environments-multi-env-design.md),
which treats capture as an optional layer.

## Method

- **Code:** the `enva/pkg/fslayer` code from the enva library stack, unmodified,
  driven by a throwaway program kept outside the repository.
- **Linux:** a 20-core Debian workstation.
- **macOS:** an Apple Silicon laptop running macOS 27.2.
- **Windows:** a Windows 11 desktop with a 4-core Intel CPU and NTFS.
- **No sudo.** On Windows the SSH session runs elevated.
- **Cleanup:** every test package was uninstalled and every scratch directory
  removed.

## Results

| | Linux | macOS | Windows |
| --- | --- | --- | --- |
| Compiles | yes | yes (`stat_darwin.go`) | yes (`stat_other.go` stub) |
| Breaks | One permission-denied directory aborts `Take` | Privacy-protected `~/Library` folders abort `Take`. Extended attributes are dropped. APFS clones are stored as separate files (a uv install: 44 MB layer vs 23 MB on Linux) | Owner, group, and ctime are zero. `WriteLayer` fails on a scoop junction (`unsupported file type`). A cold first walk reports false directory changes (254 under `%LOCALAPPDATA%`) |
| Walk time | `/usr`, 345k entries: 0.7 s | `/opt/homebrew`, 174k: 1.5–2 s. `~/Library`, 6.05M: 6m24s. A whole home did not finish in 8 min | `%LOCALAPPDATA%`, 403k: 3.2 s, or 34 s with a per-file handle for ctime. The scoop root, 120k: 1 s |
| Accuracy | `uv tool install httpie`: 3973 adds, all real. Idle 30 s: 2 noise files | `brew install hello`: 34 changes, all real. Uninstall: 6 correct whiteouts. Idle 60 s on the prefix: 0 | `scoop install jq`: 12 changes, all real. Unrelated `%LOCALAPPDATA%` churn: about 310 per idle minute. Registry writes are invisible |

## Native alternatives

- **macOS FSEvents** works without root. It reports the real writes plus
  noise (Spotlight, Application Support), with no process attribution. It is
  useful for narrowing which roots to walk.
- **macOS APFS snapshots** need root to mount and are system-wide. Not usable
  per command.
- **The Windows USN journal** is readable when elevated. It records creates
  correctly, but as file IDs with bare names, so full paths have to be rebuilt
  from parent IDs. It is volume-wide and can wrap (32 MB by default).
- **Windows VSS** is admin-only and heavyweight. Not worth it.

## Conclusions for enva

1. Capture only declared roots per OS: the package-manager prefix (Homebrew,
   scoop), toolchain prefixes, and specific caches. Never walk a whole home
   or `~/Library`.
2. Add a mode in which `Take` skips permission-denied entries and reports
   them, so that the review marks them `?`.
3. Windows:
   - store junctions and symlinks as symlinks, or skip and report them;
   - fall back to mtime and size when ctime is unavailable;
   - avoid false changes on a cold walk;
   - mark registry writes as unknown.
4. macOS:
   - use FSEvents to narrow the roots;
   - keep or explicitly strip extended attributes;
   - accept that clones are duplicated.
5. On macOS and Windows, a captured diff is a distribution package, not an
   OCI image layer for Linux.
