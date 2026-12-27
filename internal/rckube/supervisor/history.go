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
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"go.etcd.io/bbolt"
	bbolterrors "go.etcd.io/bbolt/errors"

	processwire "github.com/nekomeowww/rc/internal/common/process"
)

const (
	historyDBFileName      = "history.db"
	historyProcessesBucket = "processes"
	historyOpenTimeout     = 5 * time.Second
	// phaseLost marks a record whose supervisor stopped before the process
	// finished. The process cannot be observed again.
	phaseLost                 = "Lost"
	reasonSupervisorRestarted = "SupervisorRestarted"
)

// historyTerminal reports a phase that no supervisor will change again.
func historyTerminal(phase string) bool {
	return phase == phaseExited || phase == phaseStopped || phase == phaseLost
}

func validProcessID(id string) bool {
	return id != "" && filepath.Base(id) == id && id != "." && id != ".."
}

func degradedLostEntry(id string, completed time.Time) processwire.HistoryEntry {
	timestamp := completed.UTC()

	return processwire.HistoryEntry{
		ID:          id,
		Phase:       phaseLost,
		Reason:      reasonSupervisorRestarted,
		StartedAt:   &timestamp,
		CompletedAt: &timestamp,
	}
}

func isCorruptHistoryDBError(err error) bool {
	if err == nil || errors.Is(err, bbolterrors.ErrTimeout) {
		return false
	}

	if errors.Is(err, bbolterrors.ErrInvalid) ||
		errors.Is(err, bbolterrors.ErrChecksum) ||
		errors.Is(err, bbolterrors.ErrVersionMismatch) ||
		errors.Is(err, bbolterrors.ErrInvalidMapping) ||
		errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}

	// bbolt's internal fileSize check returns an untyped formatted error
	// ("file size too small %d") when the file is at least 4 KiB (page 0 is
	// readable) but smaller than two pages.
	return strings.Contains(err.Error(), "file size too small")
}

// CloseHistory releases the open bbolt history database handle, if any.
// Calling CloseHistory multiple times is safe and idempotent.
func (supervisor *Supervisor) CloseHistory() error {
	supervisor.historyMu.Lock()
	defer supervisor.historyMu.Unlock()

	if supervisor.historyDB == nil {
		return nil
	}

	err := supervisor.historyDB.Close()
	supervisor.historyDB = nil

	if err != nil {
		return fmt.Errorf("close process history database: %w", err)
	}

	return nil
}

// ensureHistoryOpen opens and initializes history.db ahead of child process
// launch so first-open setup and directory sync do not add latency after a
// short-lived child starts running.
func (supervisor *Supervisor) ensureHistoryOpen() error {
	return supervisor.withHistoryDB(true, func(*bbolt.DB) error {
		return nil
	})
}

func (supervisor *Supervisor) withHistoryDB(create bool, fn func(*bbolt.DB) error) error {
	supervisor.historyMu.RLock()
	if supervisor.historyDB != nil {
		defer supervisor.historyMu.RUnlock()

		return fn(supervisor.historyDB)
	}

	supervisor.historyMu.RUnlock()

	supervisor.historyMu.Lock()
	defer supervisor.historyMu.Unlock()

	store, err := supervisor.openHistoryDBLocked(create)
	if err != nil || store == nil {
		return err
	}

	return fn(store)
}

func (supervisor *Supervisor) openHistoryDBLocked(create bool) (*bbolt.DB, error) {
	if supervisor.historyDB != nil {
		return supervisor.historyDB, nil
	}

	if supervisor.stateDir == "" {
		if !create {
			return nil, nil
		}

		return nil, errors.New("state directory is required")
	}

	dbPath := filepath.Join(supervisor.stateDir, historyDBFileName)

	info, statErr := os.Stat(dbPath)
	if statErr != nil {
		if !errors.Is(statErr, os.ErrNotExist) {
			return nil, fmt.Errorf("stat process history database: %w", statErr)
		}

		if !create {
			return nil, nil
		}

		err := os.MkdirAll(supervisor.stateDir, 0o700)
		if err != nil {
			return nil, fmt.Errorf("create process history directory: %w", err)
		}
	} else if !info.IsDir() && info.Size() == 0 {
		supervisor.log().Warn(
			"process history database was empty; reinitializing",
			"path", dbPath,
		)
	}

	created := errors.Is(statErr, os.ErrNotExist)

	var (
		store *bbolt.DB
		err   error
	)

	if info != nil && info.Mode().IsRegular() && info.Size() > 0 {
		err = checkHistorySize(dbPath)
	}

	if err == nil {
		store, err = openHistoryBbolt(dbPath)
	}

	if err != nil {
		if !isCorruptHistoryDBError(err) {
			return nil, fmt.Errorf("open process history database: %w", err)
		}

		supervisor.log().Warn(
			"corrupt process history database; rebuilding",
			"path", dbPath,
			"error", err,
		)

		removeErr := os.Remove(dbPath)
		if removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
			return nil, fmt.Errorf("remove corrupt process history database: %w", removeErr)
		}

		store, err = openHistoryBbolt(dbPath)
		if err != nil {
			return nil, fmt.Errorf("rebuild process history database: %w", err)
		}

		created = true
	}

	if created {
		syncDir(supervisor.stateDir)
	}

	supervisor.historyDB = store

	return store, nil
}

// NOTICE: A writable bbolt.Open loads the freelist from the memory map.
// If truncation spared the metadata but removed the freelist, that access
// can fault before Open returns. A read-only transaction needs only metadata.
func checkHistorySize(dbPath string) error {
	store, err := bbolt.Open(dbPath, 0o600, &bbolt.Options{
		ReadOnly: true,
		Timeout:  historyOpenTimeout,
	})
	if err != nil {
		return fmt.Errorf("open process history metadata: %w", err)
	}

	err = store.View(func(tx *bbolt.Tx) error {
		info, err := os.Stat(dbPath)
		if err != nil {
			return fmt.Errorf("stat process history database: %w", err)
		}

		if info.Size() < tx.Size() {
			return fmt.Errorf("process history database has %d bytes, expected at least %d: %w", info.Size(), tx.Size(), io.ErrUnexpectedEOF)
		}

		return nil
	})

	return errors.Join(err, store.Close())
}

func openHistoryBbolt(dbPath string) (*bbolt.DB, error) {
	options := &bbolt.Options{
		Timeout: historyOpenTimeout,
	}

	store, err := bbolt.Open(dbPath, 0o600, options)
	if err != nil {
		return nil, fmt.Errorf("bbolt open: %w", err)
	}

	return store, nil
}

// recordLocked replaces the process record with its current state. The caller
// holds process.mu. History is diagnostic: a failed write never changes the
// process outcome, so the error is returned only for tests and logging.
func (process *supervisedProcess) recordLocked() error {
	entry := processwire.HistoryEntry{
		State:            cloneState(process.state),
		Command:          process.command,
		WorkingDirectory: process.workingDirectory,
		TTY:              process.tty,
		StartedAt:        process.startedAt,
		CompletedAt:      process.completedAt,
	}
	entry.AttachedClients = 0

	return process.supervisor.writeRecord(entry)
}

func (supervisor *Supervisor) writeRecord(entry processwire.HistoryEntry) error {
	if !validProcessID(entry.ID) {
		return fmt.Errorf("invalid process ID %q", entry.ID)
	}

	data, err := json.Marshal(entry)
	if err != nil {
		return fmt.Errorf("encode process record: %w", err)
	}

	return supervisor.withHistoryDB(true, func(store *bbolt.DB) error {
		err := store.Update(func(txn *bbolt.Tx) error {
			bucket, createErr := txn.CreateBucketIfNotExists([]byte(historyProcessesBucket))
			if createErr != nil {
				return fmt.Errorf("create processes bucket: %w", createErr)
			}

			putErr := bucket.Put([]byte(entry.ID), data)
			if putErr != nil {
				return fmt.Errorf("put process record %s: %w", entry.ID, putErr)
			}

			return nil
		})
		if err != nil {
			return fmt.Errorf("write process record: %w", err)
		}

		return nil
	})
}

func (supervisor *Supervisor) deleteRecords(ids []string) error {
	if len(ids) == 0 {
		return nil
	}

	return supervisor.withHistoryDB(false, func(store *bbolt.DB) error {
		err := store.Update(func(txn *bbolt.Tx) error {
			bucket := txn.Bucket([]byte(historyProcessesBucket))
			if bucket == nil {
				return nil
			}

			for _, id := range ids {
				delErr := bucket.Delete([]byte(id))
				if delErr != nil {
					return fmt.Errorf("delete process record %s: %w", id, delErr)
				}
			}

			return nil
		})
		if err != nil {
			return fmt.Errorf("delete process records: %w", err)
		}

		return nil
	})
}

// readRecords returns every valid process record in the history database.
// Corrupt entries are logged and skipped.
func (supervisor *Supervisor) readRecords() ([]processwire.HistoryEntry, error) {
	var records []processwire.HistoryEntry

	err := supervisor.withHistoryDB(false, func(store *bbolt.DB) error {
		viewErr := store.View(func(txn *bbolt.Tx) error {
			bucket := txn.Bucket([]byte(historyProcessesBucket))
			if bucket == nil {
				return nil
			}

			return bucket.ForEach(func(key, value []byte) error {
				id := string(key)

				var record processwire.HistoryEntry

				unmarshalErr := json.Unmarshal(value, &record)
				if unmarshalErr != nil {
					supervisor.log().Warn(
						"skipping corrupt process history record",
						"id", id,
						"error", unmarshalErr,
					)

					return nil
				}

				if !validProcessID(record.ID) || record.ID != id {
					supervisor.log().Warn(
						"skipping process history record with invalid ID",
						"key", id,
						"recordID", record.ID,
					)

					return nil
				}

				records = append(records, record)

				return nil
			})
		})
		if viewErr != nil {
			return fmt.Errorf("read process records: %w", viewErr)
		}

		return nil
	})
	if err != nil {
		return nil, err
	}

	return records, nil
}

// RecoverHistory marks records left Starting or Running by a previous
// supervisor as Lost, and repairs any corrupt record values in place to Lost.
// Run it before the supervisor accepts requests.
func (supervisor *Supervisor) RecoverHistory(now time.Time) error {
	completed := now.UTC()

	return supervisor.withHistoryDB(false, func(store *bbolt.DB) error {
		err := store.Update(func(txn *bbolt.Tx) error {
			bucket, createErr := txn.CreateBucketIfNotExists([]byte(historyProcessesBucket))
			if createErr != nil {
				return fmt.Errorf("create processes bucket: %w", createErr)
			}

			type recordUpdate struct {
				key   []byte
				value []byte
			}

			var (
				updates  []recordUpdate
				toDelete [][]byte
			)

			iterErr := bucket.ForEach(func(key, value []byte) error {
				id := string(key)
				if !validProcessID(id) {
					supervisor.log().Warn(
						"removing process history entry with invalid key",
						"key", id,
					)

					toDelete = append(toDelete, slices.Clone(key))

					return nil
				}

				var record processwire.HistoryEntry

				unmarshalErr := json.Unmarshal(value, &record)
				switch {
				case unmarshalErr != nil:
					supervisor.log().Warn(
						"corrupt process history record; marking Lost",
						"id", id,
						"error", unmarshalErr,
					)
					record = degradedLostEntry(id, completed)
				case !validProcessID(record.ID) || record.ID != id:
					supervisor.log().Warn(
						"process history record ID mismatch; marking Lost",
						"key", id,
						"recordID", record.ID,
					)
					record = degradedLostEntry(id, completed)
				case !historyTerminal(record.Phase):
					record.Phase = phaseLost
					record.Reason = reasonSupervisorRestarted
					record.PID = 0
					record.CompletedAt = &completed
				default:
					return nil
				}

				encoded, marshalErr := json.Marshal(record)
				if marshalErr != nil {
					return fmt.Errorf("encode recovered process record %s: %w", id, marshalErr)
				}

				updates = append(updates, recordUpdate{
					key:   slices.Clone(key),
					value: encoded,
				})

				return nil
			})
			if iterErr != nil {
				return fmt.Errorf("iterate process records: %w", iterErr)
			}

			for _, key := range toDelete {
				delErr := bucket.Delete(key)
				if delErr != nil {
					return fmt.Errorf("delete invalid process record key: %w", delErr)
				}
			}

			for _, update := range updates {
				putErr := bucket.Put(update.key, update.value)
				if putErr != nil {
					return fmt.Errorf("update recovered process record %s: %w", string(update.key), putErr)
				}
			}

			return nil
		})
		if err != nil {
			return fmt.Errorf("recover process history transaction: %w", err)
		}

		return nil
	})
}

// inspectRecord returns a finished process that a previous supervisor
// recorded. Lost, corrupt, and unfinished records stay ErrNotFound, so the
// controller still treats them as lost.
func (supervisor *Supervisor) inspectRecord(id string) (processwire.State, error) {
	if !validProcessID(id) {
		return processwire.State{}, processwire.ErrNotFound
	}

	var (
		record processwire.HistoryEntry
		found  bool
	)

	err := supervisor.withHistoryDB(false, func(store *bbolt.DB) error {
		viewErr := store.View(func(txn *bbolt.Tx) error {
			bucket := txn.Bucket([]byte(historyProcessesBucket))
			if bucket == nil {
				return nil
			}

			raw := bucket.Get([]byte(id))
			if raw == nil {
				return nil
			}

			unmarshalErr := json.Unmarshal(raw, &record)
			if unmarshalErr != nil {
				supervisor.log().Warn(
					"corrupt process history record on inspect",
					"id", id,
					"error", unmarshalErr,
				)

				return nil
			}

			if record.ID != id {
				supervisor.log().Warn(
					"process history record ID mismatch on inspect",
					"key", id,
					"recordID", record.ID,
				)

				return nil
			}

			found = true

			return nil
		})
		if viewErr != nil {
			return fmt.Errorf("inspect process record %s: %w", id, viewErr)
		}

		return nil
	})
	if err != nil {
		return processwire.State{}, err
	}

	if !found || (record.Phase != phaseExited && record.Phase != phaseStopped) {
		return processwire.State{}, processwire.ErrNotFound
	}

	return record.State, nil
}

// List returns every recorded process, newest start first. Processes this
// supervisor owns report their live state.
func (supervisor *Supervisor) List() ([]processwire.HistoryEntry, error) {
	supervisor.mu.RLock()
	defer supervisor.mu.RUnlock()

	records, err := supervisor.readRecords()
	if err != nil {
		return nil, err
	}

	byID := make(map[string]int, len(records))
	for index, record := range records {
		byID[record.ID] = index
	}

	for id, process := range supervisor.processes {
		process.mu.Lock()
		live := processwire.HistoryEntry{
			State:            cloneState(process.state),
			Command:          process.command,
			WorkingDirectory: process.workingDirectory,
			TTY:              process.tty,
			StartedAt:        process.startedAt,
			CompletedAt:      process.completedAt,
		}
		process.mu.Unlock()

		if index, ok := byID[id]; ok {
			records[index] = live
		} else {
			records = append(records, live)
		}
	}

	slices.SortFunc(records, func(left, right processwire.HistoryEntry) int {
		if order := compareTimes(right.StartedAt, left.StartedAt); order != 0 {
			return order
		}

		return cmp.Compare(left.ID, right.ID)
	})

	return records, nil
}

// PruneHistory removes finished processes beyond the policy. It returns the
// number of removed records. Active processes and legacy directories without a
// record are never removed. Removing a process directory also removes its
// at-most-once identity, which is safe only because no start request outlives
// the policy age and a WorkspaceExec record is never started twice.
func (supervisor *Supervisor) PruneHistory(policy processwire.HistoryPolicy, now time.Time) (int, error) {
	return supervisor.pruneHistory(policy, now, nil)
}

// pruneHistory applies policy to the finished records whose ID matches, or to
// every finished record when matches is nil.
func (supervisor *Supervisor) pruneHistory(policy processwire.HistoryPolicy, now time.Time, matches func(string) bool) (int, error) {
	if policy.TTLAfterFinished <= 0 && policy.MaxEntries <= 0 && policy.TranscriptTTL <= 0 {
		return 0, nil
	}

	supervisor.mu.Lock()
	defer supervisor.mu.Unlock()

	records, err := supervisor.readRecords()
	if err != nil {
		return 0, err
	}

	finished := make([]processwire.HistoryEntry, 0, len(records))

	for _, record := range records {
		if !historyTerminal(record.Phase) || record.CompletedAt == nil || matches != nil && !matches(record.ID) {
			continue
		}

		if process := supervisor.processes[record.ID]; process != nil && !process.finished() {
			continue
		}

		finished = append(finished, record)
	}

	if len(finished) == 0 {
		return 0, nil
	}

	slices.SortFunc(finished, func(left, right processwire.HistoryEntry) int {
		if order := compareTimes(right.CompletedAt, left.CompletedAt); order != 0 {
			return order
		}

		return cmp.Compare(left.ID, right.ID)
	})

	root, err := os.OpenRoot(supervisor.stateDir)
	if err != nil {
		return 0, fmt.Errorf("open root: %w", err)
	}

	defer func() { _ = root.Close() }()

	var (
		removedIDs []string
		pruneErr   error
	)

	for index, record := range finished {
		if !validProcessID(record.ID) {
			continue
		}

		age := now.Sub(*record.CompletedAt)
		expired := policy.TTLAfterFinished > 0 && age > policy.TTLAfterFinished
		overflow := policy.MaxEntries > 0 && index >= policy.MaxEntries

		if expired || overflow {
			err := root.RemoveAll(record.ID)
			if err != nil {
				pruneErr = fmt.Errorf("remove process history %s: %w", record.ID, err)

				break
			}

			delete(supervisor.processes, record.ID)
			removedIDs = append(removedIDs, record.ID)

			continue
		}

		if policy.TranscriptTTL > 0 && age > policy.TranscriptTTL {
			err := root.Remove(filepath.Join(record.ID, "transcript.log"))
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				pruneErr = fmt.Errorf("remove process transcript %s: %w", record.ID, err)

				break
			}

			err = root.Remove(filepath.Join(record.ID, dataPlaneLogFileName))
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				pruneErr = fmt.Errorf("remove data plane log %s: %w", record.ID, err)

				break
			}
		}
	}

	if len(removedIDs) > 0 {
		delErr := supervisor.deleteRecords(removedIDs)
		if delErr != nil {
			return len(removedIDs), errors.Join(pruneErr, delErr)
		}
	}

	return len(removedIDs), pruneErr
}

func (process *supervisedProcess) finished() bool {
	process.mu.Lock()
	defer process.mu.Unlock()

	return historyTerminal(process.state.Phase)
}

// compareTimes orders nil before every time. Callers that sort newest first
// swap the arguments, which also puts nil last.
func compareTimes(left, right *time.Time) int {
	switch {
	case left == nil && right == nil:
		return 0
	case left == nil:
		return -1
	case right == nil:
		return 1
	default:
		return left.Compare(*right)
	}
}

// writeFileAtomic durably replaces name inside root with mode 0o600 using a
// sibling temporary file, fsync, atomic rename, and best-effort POSIX parent
// directory sync.
func writeFileAtomic(root *os.Root, name string, data []byte) error {
	temporary := name + ".tmp"

	file, err := root.OpenFile(temporary, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("create temp file %s: %w", temporary, err)
	}

	cleanup := true

	defer func() {
		if cleanup {
			_ = root.Remove(temporary)
		}
	}()

	_, writeErr := file.Write(data)

	var syncErr error
	if writeErr == nil {
		syncErr = file.Sync()
	}

	closeErr := file.Close()

	err = errors.Join(writeErr, syncErr, closeErr)
	if err != nil {
		return fmt.Errorf("write temp file %s: %w", temporary, err)
	}

	err = root.Rename(temporary, name)
	if err != nil {
		return fmt.Errorf("rename %s: %w", name, err)
	}

	cleanup = false

	syncRootDir(root, filepath.Dir(name))

	return nil
}

func writeOwnerUID(stateDirectory, id, uid string) error {
	root, err := os.OpenRoot(stateDirectory)
	if err != nil {
		return fmt.Errorf("open root: %w", err)
	}

	defer func() { _ = root.Close() }()

	err = writeFileAtomic(root, filepath.Join(id, "owner.uid"), []byte(uid))
	if err != nil {
		return err
	}

	syncRootDir(root, ".")

	return nil
}

func syncRootDir(root *os.Root, dir string) {
	if runtime.GOOS == runtimeOSWindows {
		return
	}

	directory, err := root.Open(dir)
	if err != nil {
		return
	}

	_ = directory.Sync()
	_ = directory.Close()
}

func syncDir(path string) {
	if runtime.GOOS == runtimeOSWindows {
		return
	}

	directory, err := os.Open(path)
	if err != nil {
		return
	}

	_ = directory.Sync()
	_ = directory.Close()
}
