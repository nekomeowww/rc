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

package environments

import (
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/enva/pkg/fsproposal"
	processwire "github.com/nekomeowww/rc/internal/common/process"
)

// reviewNoteColumn is where a parenthesized note starts in a review line,
// counted in runes after the mark. A longer path pushes it right.
const reviewNoteColumn = 40

// writeReview writes the review of proposal: what the changed manifests
// declared, then one line per changed file, marked ✓ when the proposed
// EnvSpec replays it and ✗ when it lives only in the environment's snapshot
// or image, with a note on why. The files a declared overlay installs are
// counted on one line. Warnings follow.
func writeReview(w io.Writer, proposal *processwire.EnvironmentProposal, scope workspacesv1alpha1.EnvironmentScope) error {
	var b strings.Builder
	if len(proposal.Entries) == 0 {
		b.WriteString("  No files changed in this edit session.\n")
	}

	if len(proposal.Declarations) > 0 {
		b.WriteString("  Declared from changed manifests:\n")

		for _, declaration := range proposal.Declarations {
			b.WriteString(reviewLine("✓", declaration.String(), "("+declarationSource(declaration)+")"))
		}
	}

	var rebuilt []string

	counts := make(map[string]int)

	if len(proposal.Entries) > 0 {
		b.WriteString("  Changed files:\n")
	}

	for _, entry := range proposal.Entries {
		if entry.Reason == fsproposal.ReasonRebuilt {
			if counts[entry.Declaration] == 0 {
				rebuilt = append(rebuilt, entry.Declaration)
			}

			counts[entry.Declaration]++

			continue
		}

		mark := "✗"
		if entry.Kept() {
			mark = "✓"
		}

		b.WriteString(reviewLine(mark, entry.Path, reviewNote(entry, scope)))
	}

	for _, declaration := range rebuilt {
		b.WriteString(reviewLine("✓", fmt.Sprintf("%d files that %s installs", counts[declaration], declaration), "→ rebuilt by the replay"))
	}

	for _, warning := range proposal.Warnings {
		b.WriteString("  ! " + warning + "\n")
	}

	_, err := io.WriteString(w, b.String())
	if err != nil {
		return fmt.Errorf("write string: %w", err)
	}

	return nil
}

// reviewLine renders one line: the mark, the subject, and a note, which
// starts at reviewNoteColumn when it is parenthesized.
func reviewLine(mark, subject, note string) string {
	line := "  " + mark + " " + subject

	switch {
	case note == "":
	case strings.HasPrefix(note, "("):
		line += strings.Repeat(" ", max(reviewNoteColumn-utf8.RuneCountInString(subject), 2)) + note
	default:
		line += "   " + note
	}

	return line + "\n"
}

// declarationSource names where a declaration comes from: its source in its
// directory.
func declarationSource(declaration fsproposal.Declaration) string {
	if declaration.Source == "" {
		return declaration.Dir
	}

	return strings.TrimSuffix(declaration.Dir, "/") + "/" + declaration.Source
}

// reviewNote says why a changed file is kept or left out.
func reviewNote(entry fsproposal.Entry, scope workspacesv1alpha1.EnvironmentScope) string {
	switch entry.Reason {
	case fsproposal.ReasonDeclared:
		return "→ declares " + entry.Declaration
	case fsproposal.ReasonFile:
		if entry.Declaration != "" {
			return "→ kept as file, declares " + entry.Declaration
		}

		return "→ kept as file"
	case fsproposal.ReasonBinaryFile:
		return "(binary, only in the snapshot or image)"
	case fsproposal.ReasonLargeFile:
		return fmt.Sprintf("(larger than %d KiB, only in the snapshot or image)", fsproposal.MaxFileBytes>>10)
	case fsproposal.ReasonUnsupportedPath:
		if scope == workspacesv1alpha1.EnvironmentScopePrefix {
			return "(not declared by an overlay, only in the snapshot or image)"
		}

		return "(outside ~ and /workspace, only in the snapshot or image)"
	case fsproposal.ReasonMissingFile:
		return "(no longer exists)"
	case fsproposal.ReasonDeletedFile:
		return "(deleted, not replayable)"
	default:
		return ""
	}
}
