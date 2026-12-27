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
// Command command measures time to the first successful exec on a disposable Kind cluster.
package main

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/jedib0t/go-pretty/v6/table"
)

func measure(name, runner string, run func(...string) error) (err error) {
	cli := func(args ...string) error { return run(append([]string{"bin/rcctl", "-n", "rc-bench"}, args...)...) }
	wait := func(predicate string) error {
		return run("kubectl", "-n", "rc-bench", "wait", "workspace/"+name, "--timeout=150s", "--for="+predicate)
	}
	command := func() error { return cli("exec", "--no-env-passthrough", name, "--", "true") }

	defer func() {
		err = errors.Join(err, run("kubectl", "-n", "rc-bench", "delete", "workspace", name, "--ignore-not-found", "--timeout=150s"))
	}()

	results := table.NewWriter()
	results.AppendHeader(table.Row{"transition", "ready", "first command from start", "hot 1", "hot 2", "hot 3"})

	elapsed := func(start time.Time) string { return fmt.Sprintf("%.1f", time.Since(start).Seconds()*1000) }
	for _, action := range []string{"create", "wake", "wake"} {
		start := time.Now()
		if action == "create" {
			err = cli("workspace", "create", name, "--image", runner, "--storage-class", "csi-hostpath-sc", "--size", "1Gi", "--wait")
			if err != nil {
				return err
			}
		} else {
			err = cli("workspace", "start", name)
			if err != nil {
				return err
			}

			err = wait("condition=Ready")
			if err != nil {
				return err
			}
		}

		ready := elapsed(start)
		err = command()
		if err != nil {
			return err
		}

		row := table.Row{action, ready, elapsed(start)}
		for range 3 {
			start = time.Now()
			err = command()
			if err != nil {
				return err
			}

			row = append(row, elapsed(start))
		}

		results.AppendRow(row)

		err = cli("workspace", "stop", name)
		if err != nil {
			return err
		}

		err = wait(`jsonpath={.status.conditions[?(@.type=="Ready")].reason}=Suspended`)
		if err != nil {
			return err
		}
	}

	fmt.Println("## Time to successful rcctl exec (ms)")
	fmt.Println()
	fmt.Println(results.RenderMarkdown())

	return nil
}

func probe() error {
	tag := os.Getenv("E2E_IMAGE_TAG")
	if tag == "" {
		return errors.New("E2E_IMAGE_TAG is required")
	}

	cluster := cmp.Or(os.Getenv("BENCH_KIND_CLUSTER"), "rc-bench-kind")
	config, err := os.CreateTemp("", "rc-bench-*")
	if err != nil {
		return fmt.Errorf("create kubeconfig: %w", err)
	}

	defer func() { _ = os.Remove(config.Name()) }()

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	get := exec.CommandContext(ctx, "kind", "get", "kubeconfig", "--name", cluster)
	get.Stdout = config
	get.Stderr = os.Stderr
	err = errors.Join(get.Run(), config.Close())
	if err != nil {
		return err
	}

	info, err := os.Stat(config.Name())
	if err != nil {
		return fmt.Errorf("stat kubeconfig: %w", err)
	}
	if info.Size() == 0 {
		return errors.New("empty Kind kubeconfig")
	}

	return measure("command-"+strings.ToLower(rand.Text()[:10]), "example.com/rc-runner:"+tag, func(args ...string) error {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()

		cmd := exec.CommandContext(ctx, args[0], args[1:]...)

		cmd.Env = append(os.Environ(), "KUBECONFIG="+config.Name())
		cmd.Stderr = os.Stderr
		err := cmd.Run()
		if err != nil {
			return fmt.Errorf("%s: %w", cmd, err)
		}

		return nil
	})
}

func main() {
	err := probe()
	if err != nil {
		log.Fatal(err)
	}
}
