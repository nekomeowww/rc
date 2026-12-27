//go:build !windows

/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package supervisor

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.etcd.io/bbolt"
	bbolterrors "go.etcd.io/bbolt/errors"

	processwire "github.com/nekomeowww/rc/internal/common/process"
)

const (
	testHistoryTimeout = 3 * time.Second
	testSleepCommand   = "sleep"
	testCorruptDBLog   = "corrupt process history database; rebuilding"
)

func waitForExit(t *testing.T, supervisor *Supervisor, id string) {
	t.Helper()
	require.Eventually(t, func() bool {
		state, err := supervisor.Inspect(id)
		return err == nil && state.Phase == phaseExited
	}, testHistoryTimeout, 10*time.Millisecond, "wait for %s to exit", id)
}

func TestSupervisorRecordsFinishedProcessAcrossRestart(t *testing.T) {
	t.Parallel()
	assertions := assert.New(t)
	requirements := require.New(t)
	stateDirectory := t.TempDir()
	request := processwire.StartRequest{
		ID:               "recorded",
		UID:              testProcessUID,
		Command:          []string{"sh", "-c", "exit 3"},
		WorkingDirectory: t.TempDir(),
		Environment: map[string]string{
			"SECRET_TOKEN": "never-recorded",
		},
	}
	first := newTestSupervisor(t, stateDirectory, 100*time.Millisecond)
	_, err := first.Start(t.Context(), request)
	requirements.NoError(err)
	waitForExit(t, first, request.ID)
	requirements.NoError(first.CloseHistory())

	data, err := os.ReadFile(filepath.Join(stateDirectory, historyDBFileName))
	requirements.NoError(err, "persist records in history.db")
	assertions.NotContains(string(data), "never-recorded", "never record environment values")
	assertions.NoFileExists(filepath.Join(stateDirectory, request.ID, "owner.uid.tmp"), "atomic owner.uid leaves no temp file")

	second := newTestSupervisor(t, stateDirectory, 100*time.Millisecond)
	requirements.NoError(second.RecoverHistory(time.Now()))
	state, err := second.Inspect(request.ID)
	requirements.NoError(err, "report a finished process after a supervisor restart")
	assertions.Equal(phaseExited, state.Phase)
	requirements.NotNil(state.ExitCode)
	assertions.Equal(int32(3), *state.ExitCode, "keep the real exit code instead of Lost")

	entries, err := second.List()
	requirements.NoError(err)
	requirements.Len(entries, 1)
	entry := entries[0]
	assertions.Equal(request.Command, entry.Command)
	assertions.Equal(request.WorkingDirectory, entry.WorkingDirectory)
	requirements.NotNil(entry.StartedAt)
	requirements.NotNil(entry.CompletedAt)
	assertions.False(entry.CompletedAt.Before(*entry.StartedAt))

	_, err = second.Start(t.Context(), request)
	requirements.ErrorIs(err, processwire.ErrNotFound, "a recorded identity still never runs twice")
}

func TestSupervisorRecordsStartFailure(t *testing.T) {
	t.Parallel()
	requirements := require.New(t)
	stateDirectory := t.TempDir()
	supervisor := newTestSupervisor(t, stateDirectory, 100*time.Millisecond)
	request := processwire.StartRequest{
		ID:      "missing",
		UID:     testProcessUID,
		Command: []string{"/definitely/missing"},
	}
	_, err := supervisor.Start(t.Context(), request)
	requirements.NoError(err)
	requirements.NoError(supervisor.CloseHistory())

	entries, err := newTestSupervisor(t, stateDirectory, time.Second).List()
	requirements.NoError(err)
	requirements.Len(entries, 1)
	requirements.Equal(phaseExited, entries[0].Phase)
	requirements.NotNil(entries[0].ExitCode)
	requirements.Equal(int32(127), *entries[0].ExitCode)
	requirements.NotNil(entries[0].CompletedAt)
}

func TestRecoverHistoryMarksUnfinishedRecordsLost(t *testing.T) {
	t.Parallel()
	assertions := assert.New(t)
	requirements := require.New(t)
	stateDirectory := t.TempDir()
	request := processwire.StartRequest{
		ID:      "orphaned",
		UID:     testProcessUID,
		Command: []string{testSleepCommand, "30"},
	}
	first := newTestSupervisor(t, stateDirectory, 100*time.Millisecond)
	_, err := first.Start(t.Context(), request)
	requirements.NoError(err)
	t.Cleanup(func() { _, _ = first.Stop(request.ID) })
	requirements.NoError(first.CloseHistory())

	second := newTestSupervisor(t, stateDirectory, 100*time.Millisecond)
	recovered := time.Now()
	requirements.NoError(second.RecoverHistory(recovered))
	entries, err := second.List()
	requirements.NoError(err)
	requirements.Len(entries, 1)
	assertions.Equal(phaseLost, entries[0].Phase)
	assertions.Equal(reasonSupervisorRestarted, entries[0].Reason)
	assertions.Zero(entries[0].PID)
	requirements.NotNil(entries[0].CompletedAt)
	assertions.WithinDuration(recovered, *entries[0].CompletedAt, time.Second)

	_, err = second.Inspect(request.ID)
	assertions.ErrorIs(err, processwire.ErrNotFound, "the controller still marks a lost process Lost")
}

func TestListOrdersNewestStartFirstWithLiveState(t *testing.T) {
	t.Parallel()
	requirements := require.New(t)
	stateDirectory := t.TempDir()
	supervisor := newTestSupervisor(t, stateDirectory, 100*time.Millisecond)
	older := processwire.StartRequest{
		ID:      "older",
		UID:     testProcessUID,
		Command: []string{testTrueCommand},
	}
	_, err := supervisor.Start(t.Context(), older)
	requirements.NoError(err)
	waitForExit(t, supervisor, older.ID)
	newer := processwire.StartRequest{
		ID:      "newer",
		UID:     testProcessUID,
		Command: []string{testSleepCommand, "30"},
	}
	_, err = supervisor.Start(t.Context(), newer)
	requirements.NoError(err)
	t.Cleanup(func() { _, _ = supervisor.Stop(newer.ID) })

	entries, err := supervisor.List()
	requirements.NoError(err)
	requirements.Len(entries, 2)
	requirements.Equal(newer.ID, entries[0].ID)
	requirements.Equal(phaseRunning, entries[0].Phase, "report live state for an owned process")
	requirements.Equal(older.ID, entries[1].ID)
}

func TestPruneHistoryAppliesAgeCountAndTranscriptBounds(t *testing.T) {
	t.Parallel()
	assertions := assert.New(t)
	requirements := require.New(t)
	stateDirectory := t.TempDir()
	now := time.Date(2026, 10, 20, 0, 0, 0, 0, time.UTC)
	day := 24 * time.Hour

	supervisor := newTestSupervisor(t, stateDirectory, time.Second)
	write := func(id, phase string, completedAgo time.Duration) {
		t.Helper()
		requirements.NoError(os.MkdirAll(filepath.Join(stateDirectory, id), 0o700))
		requirements.NoError(os.WriteFile(filepath.Join(stateDirectory, id, "owner.uid"), []byte(testProcessUID), 0o600))
		requirements.NoError(os.WriteFile(filepath.Join(stateDirectory, id, "transcript.log"), []byte(id), 0o600))
		entry := processwire.HistoryEntry{
			ID:      id,
			UID:     testProcessUID,
			Phase:   phase,
			Command: []string{testTrueCommand},
		}
		started := now.Add(-completedAgo - time.Minute)
		entry.StartedAt = &started

		if historyTerminal(phase) {
			completed := now.Add(-completedAgo)
			entry.CompletedAt = &completed
		}

		requirements.NoError(supervisor.writeRecord(entry))
	}

	write("expired", phaseExited, 91*day)
	write("overflow", phaseStopped, 30*day)
	write("old-transcript", phaseLost, 20*day)
	write("recent", phaseExited, day)
	write("active", phaseRunning, 200*day)
	requirements.NoError(os.MkdirAll(filepath.Join(stateDirectory, "legacy"), 0o700))
	requirements.NoError(os.WriteFile(filepath.Join(stateDirectory, "legacy", "owner.uid"), []byte(testProcessUID), 0o600))

	removed, err := supervisor.PruneHistory(processwire.HistoryPolicy{
		TTLAfterFinished: 90 * day,
		MaxEntries:       2,
		TranscriptTTL:    14 * day,
	}, now)
	requirements.NoError(err)
	assertions.Equal(2, removed)

	assertions.NoDirExists(filepath.Join(stateDirectory, "expired"), "remove a record past ttlAfterFinished")
	assertions.NoDirExists(filepath.Join(stateDirectory, "overflow"), "remove the oldest record beyond maxEntries")
	assertions.NoFileExists(filepath.Join(stateDirectory, "old-transcript", "transcript.log"), "remove a transcript past transcriptTTL")
	assertions.FileExists(filepath.Join(stateDirectory, "recent", "transcript.log"))
	assertions.FileExists(filepath.Join(stateDirectory, "active", "owner.uid"), "never prune an unfinished record")
	assertions.FileExists(filepath.Join(stateDirectory, "legacy", "owner.uid"), "skip a legacy directory without a record")

	entries, err := supervisor.List()
	requirements.NoError(err)

	remainingIDs := make([]string, 0, len(entries))
	for _, entry := range entries {
		remainingIDs = append(remainingIDs, entry.ID)
	}

	assertions.ElementsMatch([]string{"old-transcript", "recent", "active"}, remainingIDs, "keep records within bounds and delete pruned records from history.db")

	removed, err = supervisor.PruneHistory(processwire.HistoryPolicy{}, now)
	requirements.NoError(err)
	assertions.Zero(removed, "a zero policy disables retention")
}

func TestPrepareTranscriptScopeRemovesInheritedRecords(t *testing.T) {
	t.Parallel()
	requirements := require.New(t)
	stateDirectory := t.TempDir()
	requirements.NoError(PrepareTranscriptScope(stateDirectory, "source-uid"))

	source := newTestSupervisor(t, stateDirectory, time.Second)
	requirements.NoError(source.writeRecord(processwire.HistoryEntry{
		ID:    "copied",
		Phase: phaseExited,
	}))
	requirements.NoError(source.CloseHistory())
	requirements.FileExists(filepath.Join(stateDirectory, historyDBFileName))

	requirements.NoError(PrepareTranscriptScope(stateDirectory, "clone-uid"))
	requirements.NoFileExists(filepath.Join(stateDirectory, historyDBFileName), "a clone does not inherit another target's history")

	clone := newTestSupervisor(t, stateDirectory, time.Second)
	entries, err := clone.List()
	requirements.NoError(err)
	requirements.Empty(entries)
}

func TestWriteRecordRejectsInvalidProcessID(t *testing.T) {
	t.Parallel()

	sup := newTestSupervisor(t, t.TempDir(), time.Second)

	for _, invalid := range []string{"", ".", "..", "../escape", "nested/id"} {
		err := sup.writeRecord(processwire.HistoryEntry{
			ID:    invalid,
			Phase: phaseExited,
		})
		require.Error(t, err, "reject invalid ID %q", invalid)
	}
}

func TestRecoverHistoryRebuildsCorruptDatabase(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		prepareDB func(t *testing.T, dbPath string)
		wantLog   string
	}{
		{
			name: "zero-byte file",
			prepareDB: func(t *testing.T, dbPath string) {
				t.Helper()
				require.NoError(t, os.WriteFile(dbPath, nil, 0o600))
			},
			wantLog: "process history database was empty; reinitializing",
		},
		{
			name: "truncated header",
			prepareDB: func(t *testing.T, dbPath string) {
				t.Helper()
				require.NoError(t, os.WriteFile(dbPath, []byte("short-corrupt-header"), 0o600))
			},
			wantLog: testCorruptDBLog,
		},
		{
			name: "truncated single page",
			prepareDB: func(t *testing.T, dbPath string) {
				t.Helper()
				// 4 KiB triggers bbolt's internal "file size too small" check.
				require.NoError(t, os.WriteFile(dbPath, bytes.Repeat([]byte{0xAB}, 4096), 0o600))
			},
			wantLog: testCorruptDBLog,
		},
		{
			name: "valid metadata but missing data pages",
			prepareDB: func(t *testing.T, dbPath string) {
				t.Helper()

				store, err := openHistoryBbolt(dbPath)
				require.NoError(t, err)

				pageSize := store.Info().PageSize
				require.NoError(t, store.Close())
				require.NoError(t, os.Truncate(dbPath, 2*int64(pageSize)))
			},
			wantLog: testCorruptDBLog,
		},
		{
			name: "random garbage bytes",
			prepareDB: func(t *testing.T, dbPath string) {
				t.Helper()
				require.NoError(t, os.WriteFile(dbPath, bytes.Repeat([]byte("corrupt-page-data!"), 4096), 0o600))
			},
			wantLog: testCorruptDBLog,
		},
		{
			name: "corrupted both meta pages checksum",
			prepareDB: func(t *testing.T, dbPath string) {
				t.Helper()

				store, err := openHistoryBbolt(dbPath)
				require.NoError(t, err)

				pageSize := store.Info().PageSize
				require.NoError(t, store.Close())

				raw, err := os.ReadFile(dbPath)
				require.NoError(t, err)
				require.GreaterOrEqual(t, len(raw), pageSize*2)

				// Flip bytes inside both meta pages (keeping magic intact so
				// checksum validation triggers ErrChecksum).
				raw[32] ^= 0xFF
				raw[pageSize+32] ^= 0xFF
				require.NoError(t, os.WriteFile(dbPath, raw, 0o600))
			},
			wantLog: testCorruptDBLog,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			stateDir := t.TempDir()
			dbPath := filepath.Join(stateDir, historyDBFileName)
			testCase.prepareDB(t, dbPath)

			var logBuf bytes.Buffer

			logger := slog.New(slog.NewTextHandler(&logBuf, nil))

			sup := newTestSupervisor(t, stateDir, 100*time.Millisecond, WithLogger(logger))
			require.NoError(t, sup.RecoverHistory(time.Now()))
			assert.Contains(t, logBuf.String(), testCase.wantLog)

			entries, err := sup.List()
			require.NoError(t, err)
			assert.Empty(t, entries)

			// Supervisor starts and persists new processes cleanly on the rebuilt DB.
			request := processwire.StartRequest{
				ID:      "fresh-after-corrupt",
				UID:     testProcessUID,
				Command: []string{testTrueCommand},
			}
			_, err = sup.Start(t.Context(), request)
			require.NoError(t, err)
			waitForExit(t, sup, request.ID)
			require.NoError(t, sup.CloseHistory())

			restarted := newTestSupervisor(t, stateDir, 100*time.Millisecond)
			require.NoError(t, restarted.RecoverHistory(time.Now()))
			state, err := restarted.Inspect(request.ID)
			require.NoError(t, err)
			assert.Equal(t, phaseExited, state.Phase)
		})
	}
}

func TestRecoverHistoryPreservesDataWhenSingleMetaPageCorrupted(t *testing.T) {
	t.Parallel()

	stateDir := t.TempDir()
	first := newTestSupervisor(t, stateDir, 100*time.Millisecond)

	now := time.Now().UTC().Truncate(time.Second)
	exitCode := int32(0)
	require.NoError(t, first.writeRecord(processwire.HistoryEntry{
		ID:          "first-survived",
		UID:         testProcessUID,
		Phase:       phaseExited,
		ExitCode:    &exitCode,
		StartedAt:   &now,
		CompletedAt: &now,
	}))
	// Commit a second transaction so both meta0 and meta1 hold valid committed snapshots.
	require.NoError(t, first.writeRecord(processwire.HistoryEntry{
		ID:          "second-survived",
		UID:         testProcessUID,
		Phase:       phaseExited,
		ExitCode:    &exitCode,
		StartedAt:   &now,
		CompletedAt: &now,
	}))
	require.NoError(t, first.CloseHistory())

	dbPath := filepath.Join(stateDir, historyDBFileName)
	raw, err := os.ReadFile(dbPath)
	require.NoError(t, err)

	// Corrupt only page 0; bbolt falls back to the intact second meta page.
	raw[32] ^= 0xFF
	require.NoError(t, os.WriteFile(dbPath, raw, 0o600))

	second := newTestSupervisor(t, stateDir, 100*time.Millisecond)
	require.NoError(t, second.RecoverHistory(time.Now()))

	state, err := second.Inspect("first-survived")
	require.NoError(t, err, "bbolt dual meta page preserves committed data on single-page corruption")
	assert.Equal(t, phaseExited, state.Phase)
}

func TestRecoverHistoryRepairsCorruptRecordValuesInPlace(t *testing.T) {
	t.Parallel()

	stateDir := t.TempDir()
	dbPath := filepath.Join(stateDir, historyDBFileName)

	store, err := openHistoryBbolt(dbPath)
	require.NoError(t, err)

	started := time.Date(2026, 10, 19, 12, 0, 0, 0, time.UTC)
	exitCode := int32(5)
	goodExited, err := json.Marshal(processwire.HistoryEntry{
		ID:          "good-exited",
		UID:         testProcessUID,
		Phase:       phaseExited,
		ExitCode:    &exitCode,
		Command:     []string{"sh", "-c", "exit 5"},
		StartedAt:   &started,
		CompletedAt: &started,
	})
	require.NoError(t, err)

	goodRunning, err := json.Marshal(processwire.HistoryEntry{
		ID:        "good-running",
		UID:       testProcessUID,
		Phase:     phaseRunning,
		PID:       4242,
		Command:   []string{testSleepCommand, "30"},
		StartedAt: &started,
	})
	require.NoError(t, err)

	mismatch, err := json.Marshal(processwire.HistoryEntry{
		ID:          "wrong-id",
		UID:         testProcessUID,
		Phase:       phaseExited,
		StartedAt:   &started,
		CompletedAt: &started,
	})
	require.NoError(t, err)

	require.NoError(t, store.Update(func(txn *bbolt.Tx) error {
		bucket, createErr := txn.CreateBucketIfNotExists([]byte(historyProcessesBucket))
		require.NoError(t, createErr)
		require.NoError(t, bucket.Put([]byte("good-exited"), goodExited))
		require.NoError(t, bucket.Put([]byte("good-running"), goodRunning))
		require.NoError(t, bucket.Put([]byte("corrupt-json"), []byte("{truncated")))
		require.NoError(t, bucket.Put([]byte("id-mismatch"), mismatch))
		require.NoError(t, bucket.Put([]byte("../invalid-key"), goodExited))

		return nil
	}))
	require.NoError(t, store.Close())

	var logBuf bytes.Buffer

	logger := slog.New(slog.NewTextHandler(&logBuf, nil))

	recoveredAt := time.Date(2026, 10, 20, 0, 0, 0, 0, time.UTC)
	sup := newTestSupervisor(t, stateDir, time.Second, WithLogger(logger))
	require.NoError(t, sup.RecoverHistory(recoveredAt))

	assert.Contains(t, logBuf.String(), "corrupt process history record; marking Lost")
	assert.Contains(t, logBuf.String(), "process history record ID mismatch; marking Lost")
	assert.Contains(t, logBuf.String(), "removing process history entry with invalid key")

	entries, err := sup.List()
	require.NoError(t, err)

	byID := make(map[string]processwire.HistoryEntry, len(entries))
	for _, entry := range entries {
		byID[entry.ID] = entry
	}

	require.Len(t, byID, 4)
	assert.Equal(t, phaseExited, byID["good-exited"].Phase)
	assert.Equal(t, phaseLost, byID["good-running"].Phase)
	assert.Zero(t, byID["good-running"].PID)

	corruptEntry := byID["corrupt-json"]
	assert.Equal(t, "corrupt-json", corruptEntry.ID)
	assert.Equal(t, phaseLost, corruptEntry.Phase)
	assert.Equal(t, reasonSupervisorRestarted, corruptEntry.Reason)
	require.NotNil(t, corruptEntry.CompletedAt)
	assert.True(t, corruptEntry.CompletedAt.Equal(recoveredAt))

	mismatchEntry := byID["id-mismatch"]
	assert.Equal(t, "id-mismatch", mismatchEntry.ID)
	assert.Equal(t, phaseLost, mismatchEntry.Phase)
	assert.Equal(t, reasonSupervisorRestarted, mismatchEntry.Reason)

	// Inspect returns ErrNotFound for repaired Lost entries, while keeping Exited intact.
	state, err := sup.Inspect("good-exited")
	require.NoError(t, err)
	assert.Equal(t, phaseExited, state.Phase)

	_, err = sup.Inspect("corrupt-json")
	require.ErrorIs(t, err, processwire.ErrNotFound)

	_, err = sup.Inspect("id-mismatch")
	require.ErrorIs(t, err, processwire.ErrNotFound)

	// Repaired entries are prunable once past TTLAfterFinished.
	removed, err := sup.PruneHistory(processwire.HistoryPolicy{
		TTLAfterFinished: time.Minute,
	}, recoveredAt.Add(2*time.Minute))
	require.NoError(t, err)
	assert.Equal(t, 4, removed)

	entries, err = sup.List()
	require.NoError(t, err)
	assert.Empty(t, entries)
}

func TestListAndInspectSkipCorruptRecordValuesWithoutRecovery(t *testing.T) {
	t.Parallel()

	stateDir := t.TempDir()
	dbPath := filepath.Join(stateDir, historyDBFileName)

	store, err := openHistoryBbolt(dbPath)
	require.NoError(t, err)

	now := time.Now().UTC().Truncate(time.Second)
	validData, err := json.Marshal(processwire.HistoryEntry{
		ID:          "valid-entry",
		UID:         testProcessUID,
		Phase:       phaseExited,
		StartedAt:   &now,
		CompletedAt: &now,
	})
	require.NoError(t, err)

	require.NoError(t, store.Update(func(txn *bbolt.Tx) error {
		bucket, createErr := txn.CreateBucketIfNotExists([]byte(historyProcessesBucket))
		require.NoError(t, createErr)
		require.NoError(t, bucket.Put([]byte("valid-entry"), validData))
		require.NoError(t, bucket.Put([]byte("broken-entry"), []byte("{not-json")))

		return nil
	}))
	require.NoError(t, store.Close())

	var logBuf bytes.Buffer

	logger := slog.New(slog.NewTextHandler(&logBuf, nil))
	sup := newTestSupervisor(t, stateDir, time.Second, WithLogger(logger))

	entries, err := sup.List()
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Equal(t, "valid-entry", entries[0].ID)
	assert.Contains(t, logBuf.String(), "skipping corrupt process history record")

	_, err = sup.Inspect("broken-entry")
	require.ErrorIs(t, err, processwire.ErrNotFound)
	assert.Contains(t, logBuf.String(), "corrupt process history record on inspect")
}

func TestIsCorruptHistoryDBError(t *testing.T) {
	t.Parallel()

	assert.False(t, isCorruptHistoryDBError(nil))
	assert.False(t, isCorruptHistoryDBError(bbolterrors.ErrTimeout), "lock timeout must never delete an active database")
	assert.False(t, isCorruptHistoryDBError(os.ErrPermission), "permission errors must not be treated as corruption")

	assert.True(t, isCorruptHistoryDBError(bbolterrors.ErrInvalid))
	assert.True(t, isCorruptHistoryDBError(bbolterrors.ErrChecksum))
	assert.True(t, isCorruptHistoryDBError(bbolterrors.ErrVersionMismatch))
	assert.True(t, isCorruptHistoryDBError(bbolterrors.ErrInvalidMapping))
	assert.True(t, isCorruptHistoryDBError(io.ErrUnexpectedEOF))
	assert.True(t, isCorruptHistoryDBError(errors.New("file size too small 4096")))
	assert.True(t, isCorruptHistoryDBError(errors.New("bbolt open: file size too small 4096")))
}

func TestWriteFileAtomicDurabilityAndTempCleanup(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	require.NoError(t, err)
	t.Cleanup(func() { _ = root.Close() })

	require.NoError(t, writeFileAtomic(root, "owner.uid", []byte("uid-123")))

	data, err := root.ReadFile("owner.uid")
	require.NoError(t, err)
	assert.Equal(t, "uid-123", string(data))
	assert.NoFileExists(t, filepath.Join(dir, "owner.uid.tmp"))

	info, err := os.Stat(filepath.Join(dir, "owner.uid"))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())

	// Make rename fail by placing a non-empty directory at the destination path.
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "blocked", "nested"), 0o700))

	err = writeFileAtomic(root, "blocked", []byte("data"))
	require.Error(t, err)
	assert.NoFileExists(t, filepath.Join(dir, "blocked.tmp"), "clean up temporary file when rename fails")
}
