// Package fspath holds validated slash-separated path values that do not
// depend on the operating system running the code.
//
// Abs is an absolute path inside a workload's filesystem, such as a Linux
// container: /opt/example/envs or /home/user/.cache. Rel is a clean relative
// path that cannot leave the directory it is joined to, such as a file name
// in an archive, an fs.FS, or an EnvSpec overlay. Both reject backslashes,
// so a Windows-style name like ..\..\x never passes as one segment.
//
// Paths of the machine running the code stay plain strings handled with
// path/filepath and os.Root. Converting between the two goes through
// Localize, which turns a value into an OS path under an OS root, and
// NewAbsFromLocal or NewRelFromLocal, which turn an OS path back.
package fspath
