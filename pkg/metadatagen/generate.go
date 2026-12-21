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

package metadatagen

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// Config controls where metadata YAML files are read from and where generated
// Go and Markdown outputs are written.
type Config struct {
	InputDir       string
	Domain         string
	PackagePath    string
	PackageName    string
	GoOutput       string
	MarkdownOutput string
}

// Output holds the rendered Go source and Markdown reference bytes.
type Output struct {
	Go       []byte
	Markdown []byte
}

// Generate loads and validates the YAML registry in cfg.InputDir and renders
// both the Go registry source and the Markdown reference document.
func Generate(cfg Config) (*Output, error) {
	if cfg.InputDir == "" {
		return nil, errors.New("input directory must not be empty")
	}

	if cfg.PackageName == "" {
		cfg.PackageName = "metadata"
	}

	if cfg.PackagePath == "" {
		cfg.PackagePath = "github.com/nekomeowww/rc/apis/kubernetes/" + cfg.PackageName
	}

	catalog, err := LoadDir(cfg.InputDir, cfg.Domain)
	if err != nil {
		return nil, err
	}

	goSrc, err := renderGo(catalog, cfg.PackagePath, cfg.PackageName)
	if err != nil {
		return nil, fmt.Errorf("render Go metadata: %w", err)
	}

	markdown := renderMarkdown(catalog)

	return &Output{
		Go:       goSrc,
		Markdown: markdown,
	}, nil
}

// Write generates all artifacts and writes them to cfg.GoOutput and
// cfg.MarkdownOutput when non-empty.
func Write(cfg Config) error {
	out, err := Generate(cfg)
	if err != nil {
		return err
	}

	if cfg.GoOutput != "" {
		err = writeFile(cfg.GoOutput, out.Go)
		if err != nil {
			return fmt.Errorf("write Go output %q: %w", cfg.GoOutput, err)
		}
	}

	if cfg.MarkdownOutput != "" {
		err = writeFile(cfg.MarkdownOutput, out.Markdown)
		if err != nil {
			return fmt.Errorf("write Markdown output %q: %w", cfg.MarkdownOutput, err)
		}
	}

	return nil
}

func writeFile(targetPath string, content []byte) error {
	dir := filepath.Dir(targetPath)
	if dir != "" && dir != "." {
		err := os.MkdirAll(dir, 0o755)
		if err != nil {
			return fmt.Errorf("create output directory %q: %w", dir, err)
		}
	}

	err := os.WriteFile(targetPath, content, 0o644)
	if err != nil {
		return fmt.Errorf("write file: %w", err)
	}

	return nil
}
