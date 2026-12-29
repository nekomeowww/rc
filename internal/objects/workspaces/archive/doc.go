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

// Package archive plans Workspace home-volume archiving and renders the
// Kubernetes Pods, Jobs, initContainers, Secrets, and naming contracts used by
// the Kopia, ext4-block, and CSI VolumeSnapshot backends.
//
// This package stays free of cloud SDK dependencies so planners and CLI
// binaries (such as rcctl) can import it without linking the AWS SDK; S3/STS
// client construction lives exclusively in the s3archive subpackage.
package archive
