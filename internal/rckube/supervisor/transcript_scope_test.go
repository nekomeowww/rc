package supervisor

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTranscriptScopePreservesRestartsAndPrunesInheritedCopies(t *testing.T) {
	t.Parallel()

	directory := t.TempDir()
	processDirectory := filepath.Join(directory, "old-process")
	require.NoError(t, os.MkdirAll(processDirectory, 0o700))

	transcript := filepath.Join(processDirectory, "transcript.log")
	dataPlaneLog := filepath.Join(processDirectory, dataPlaneLogFileName)
	owner := filepath.Join(processDirectory, "owner.uid")
	historyDB := filepath.Join(directory, historyDBFileName)

	require.NoError(t, os.WriteFile(transcript, []byte("source debug log"), 0o600))
	require.NoError(t, os.WriteFile(dataPlaneLog, []byte("source dataplane log"), 0o600))
	require.NoError(t, os.WriteFile(owner, []byte("uid"), 0o600))
	require.NoError(t, os.WriteFile(historyDB, []byte("source history db"), 0o600))

	require.NoError(t, PrepareTranscriptScope(directory, "environment/draft-1"))
	require.FileExists(t, transcript, "legacy volumes are adopted without losing history")
	require.FileExists(t, historyDB, "legacy volumes keep history.db on initial adoption")
	require.NoFileExists(t, filepath.Join(directory, ".scope.tmp"), "atomic write leaves no temporary marker")

	require.NoError(t, PrepareTranscriptScope(directory, "environment/draft-1"))
	require.FileExists(t, transcript, "restarting the same home preserves history")
	require.FileExists(t, historyDB, "restarting the same home preserves history.db")

	// ROOT CAUSE: PVC cloning also copied .rc/processes; a CR-based collector
	// cannot enumerate those independent descendants once they become Workspaces.
	require.NoError(t, PrepareTranscriptScope(directory, "workspace/independent"))
	require.NoFileExists(t, transcript, "a cloned target must not inherit the source's transcripts")
	require.NoFileExists(t, dataPlaneLog, "a cloned target must not inherit the source's data plane logs")
	require.NoFileExists(t, historyDB, "a cloned target must not inherit the source's history.db")
	require.FileExists(t, owner, "never erase an at-most-once tombstone")
	require.NoFileExists(t, filepath.Join(directory, ".scope.tmp"), "atomic write leaves no temporary marker")

	require.NoError(t, os.WriteFile(transcript, []byte("new target history"), 0o600))
	require.NoError(t, os.WriteFile(historyDB, []byte("new target history db"), 0o600))
	require.NoError(t, PrepareTranscriptScope(directory, "workspace/independent"))
	require.FileExists(t, transcript)
	require.FileExists(t, historyDB)
}
