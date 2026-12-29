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

package archive

const (
	testBucket              = "bucket-1"
	testRegion              = "us-west-2"
	testWorkspaceName       = "ws-1"
	testNamespace           = "default"
	testHomeClaimName       = "ws-1-home"
	testArchivePrefix       = "cluster/default/ws-1"
	testPoolLabelKey        = "pool"
	testPoolWorkersValue    = "workers"
	testRCKubeImage         = "rc-kube:test"
	testAccessKeyID         = "AKIA-TEST"
	testSTSAccessKeyID      = "ASIA-TEST"
	testSecretAccessKey     = "secret-val"
	testSessionToken        = "token-val"
	testRoleARN             = "arn:aws:iam::123456789012:role/archive"
	testSessionDurationEnv  = "RC_ARCHIVE_SESSION_DURATION"
	testExtraArgOverrideOpt = "--override-hostname=ws"
)
