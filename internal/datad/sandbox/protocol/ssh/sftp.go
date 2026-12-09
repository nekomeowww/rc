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

package datadssh

import (
	"errors"
	"io"
	"time"

	charmssh "charm.land/ssh"
	"github.com/pkg/sftp"
)

func (s *Server) handleSFTP(sess charmssh.Session) {
	if s.supervisor != nil {
		s.supervisor.Touch(time.Now())
		defer s.supervisor.Touch(time.Now())
	}

	opts := []sftp.ServerOption{}
	if s.env.WorkspaceDir != "" {
		opts = append(opts, sftp.WithServerWorkingDirectory(s.env.WorkspaceDir))
	}

	server, err := sftp.NewServer(sess, opts...)
	if err != nil {
		_ = sess.Exit(1)
		return
	}

	go func() {
		<-sess.Context().Done()

		_ = server.Close()
	}()

	serveErr := server.Serve()
	if serveErr != nil && !errors.Is(serveErr, io.EOF) {
		_ = sess.Exit(1)
	} else {
		_ = sess.Exit(0)
	}

	_ = server.Close()
}
