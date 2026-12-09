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

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/KimMachineGun/automemlimit/memlimit"

	"github.com/nekomeowww/rc/internal/cli/rckube"
	runtime "github.com/nekomeowww/rc/internal/runtime/rckube"
)

func main() {
	os.Exit(run())
}

func run() int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	program := strings.TrimSuffix(strings.ToLower(filepath.Base(os.Args[0])), ".exe")
	command := rckube.NewCommand()
	prefix := "rc-kube"

	if program == runtime.EnvaName {
		command = rckube.NewEnvaCommand()
		prefix = runtime.EnvaName
	} else {
		_, _ = memlimit.Set(memlimit.WithProvider(memlimit.FromCgroup))
	}

	err := command.ExecuteContext(ctx)
	if err != nil {
		if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
			return exitErr.ExitCode()
		}

		_, _ = fmt.Fprintf(os.Stderr, "%s: error: %v\n", prefix, err)

		return 2
	}

	return 0
}
