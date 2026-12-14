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
	"time"

	"github.com/spf13/pflag"

	rcnative "github.com/nekomeowww/rc/internal/runtime/native"
)

// supervisorOptions configures the core process supervisor and transcript store.
type supervisorOptions struct {
	socketPath         string
	healthListen       string
	stateDirectory     string
	transcriptScope    string
	stopGrace          time.Duration
	maxTranscriptBytes int64
}

func (o *supervisorOptions) addFlags(fs *pflag.FlagSet) {
	fs.StringVar(&o.socketPath, "socket", rcnative.Current().Endpoint,
		"Local Unix socket or Windows named pipe")
	fs.StringVar(&o.healthListen, "health-listen", "",
		"Optional TCP address for the HTTP /healthz probe listener (for example :18080)")
	fs.StringVar(&o.transcriptScope, "transcript-scope", "",
		"Persistent target identity used to discard inherited transcript copies")
	fs.StringVar(&o.stateDirectory, "state-dir", rcnative.Current().StateDirectory(),
		"Persistent process state directory")
	fs.DurationVar(&o.stopGrace, "stop-grace", 10*time.Second,
		"Process stop grace period before forced tree termination")
	fs.Int64Var(&o.maxTranscriptBytes, "max-transcript-bytes", 64<<20,
		"Maximum durable bytes retained per process; zero disables")
}
