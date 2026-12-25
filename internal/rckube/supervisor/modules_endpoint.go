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
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"sync"

	"github.com/nekomeowww/rc/internal/common/podmanifest"
)

// ServeModules answers only the ping and modules actions of the local
// protocol on listener until ctx ends. A container without a Supervisor,
// such as the Docker sidecar, serves its Module table with it, so
// `rc-kube modules` works there as in the runtime container. Every other
// action answers "unknown action", like an rc-kube without it. When ctx
// ends it closes the listener and every open connection, and returns once
// their handlers return.
func ServeModules(ctx context.Context, listener net.Listener, report func() podmanifest.ModuleReport) error {
	var handlers sync.WaitGroup
	defer handlers.Wait()

	stop := context.AfterFunc(ctx, func() { _ = listener.Close() })
	defer stop()

	for {
		connection, err := listener.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}

			return fmt.Errorf("accept rc-kube connection: %w", err)
		}

		handlers.Go(func() {
			// A client that never sends a full request line must not keep
			// ServeModules, and with it the container, from stopping.
			stopConnection := context.AfterFunc(ctx, func() { _ = connection.Close() })
			defer stopConnection()

			answerModules(connection, report)
		})
	}
}

func answerModules(connection net.Conn, report func() podmanifest.ModuleReport) {
	defer func() { _ = connection.Close() }()

	line, err := bufio.NewReader(connection).ReadBytes('\n')
	if err != nil {
		_ = writeProtocolResponse(connection, protocolResponse{Error: err.Error(), Code: protocolCodeBadRequest})

		return
	}

	request := new(protocolRequest)

	err = json.Unmarshal(line, request)
	if err != nil {
		_ = writeProtocolResponse(connection, protocolResponse{Error: err.Error(), Code: protocolCodeBadRequest})

		return
	}

	switch {
	case request.Version != protocolVersion:
		_ = writeProtocolResponse(connection, protocolResponse{Error: "unsupported protocol version", Code: "version"})
	case request.Action == protocolActionPing:
		_ = writeProtocolResponse(connection, protocolResponse{})
	case request.Action == protocolActionModules:
		table := report()
		_ = writeProtocolResponse(connection, protocolResponse{Modules: &table})
	default:
		_ = writeProtocolResponse(connection, protocolResponse{Error: protocolErrorUnknown, Code: protocolCodeBadRequest})
	}
}
