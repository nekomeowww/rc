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

package repositories

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	"github.com/nekomeowww/rc/internal/k8s/podspec"
	k8spodspec "github.com/nekomeowww/rc/pkg/k8s/podspec"
)

type submoduleMode string

type checkoutAuthMode string

const (
	RepositoryCheckoutContainer                    = "bootstrap"
	RepositoryGitSSHCommand                        = "GIT_SSH_COMMAND"
	repositoryCredentialRoot                       = "/run/rc/credentials"
	RepositorySubmoduleModeNone      submoduleMode = "none"
	RepositorySubmoduleModeDirect    submoduleMode = "direct"
	RepositorySubmoduleModeRecursive submoduleMode = "recursive"
	RepositorySubmoduleFailurePrefix               = "submodule-failed "

	checkoutAuthModeNone        checkoutAuthMode = "none"
	checkoutAuthModeSSH         checkoutAuthMode = "ssh"
	checkoutAuthModeBasic       checkoutAuthMode = "basic"
	checkoutAuthModeBearer      checkoutAuthMode = "bearer"
	checkoutAuthModeHeaders     checkoutAuthMode = "headers"
	checkoutAuthModeUnsupported checkoutAuthMode = "unsupported"
)

// NOTICE: a checkout Job retries failed attempts so that a transient network
// error, such as a TLS connection reset during fetch, does not fail the
// Repository. The Job controller delays each retry exponentially (10s, 20s,
// 40s, capped at 6 minutes); see
// https://kubernetes.io/docs/concepts/workloads/controllers/job/#pod-backoff-failure-policy.
// The checkout script exits with the two codes below for failures that a
// retry cannot fix, and the Job's PodFailurePolicy fails at once on them.
const (
	RepositoryCheckoutBackoffLimit   int32 = 3
	RepositoryCheckoutExitUsage      int32 = 64
	RepositoryCheckoutExitSubmodules int32 = 65
)

// CheckoutResult is the checkout container's termination message: the
// resolved commit, then one line per submodule the script could not update.
// Diagnostic contains only a known failure label, never the checkout log.
type CheckoutResult struct {
	Commit            string
	SubmoduleFailures []string
	Diagnostic        string
}

func ParseCheckoutResult(message string) CheckoutResult {
	lines := strings.Split(strings.TrimSpace(message), "\n")

	commit := strings.TrimSpace(lines[0])
	if !resolvedCommitPattern.MatchString(commit) {
		return CheckoutResult{Diagnostic: CheckoutDiagnostic(message)}
	}

	result := CheckoutResult{Commit: commit}

	for _, line := range lines[1:] {
		failure, ok := strings.CutPrefix(strings.TrimSpace(line), RepositorySubmoduleFailurePrefix)
		if !ok {
			continue
		}

		if commit, path, ok := strings.Cut(failure, " "); ok && resolvedCommitPattern.MatchString(commit) && path != "" {
			result.SubmoduleFailures = append(result.SubmoduleFailures, path+" at "+commit)
		}
	}

	return result
}

// CheckoutDiagnostic recognizes fixed labels in older Pods' log tails and
// legacy Repository conditions. Even a single Git error line can contain
// a credential, so never return any part of the input.
func CheckoutDiagnostic(message string) string {
	for _, label := range []string{
		"fatal: early EOF",
		"Could not resolve host",
		"Authentication failed",
		"Host key verification failed",
		"Could not read from remote repository",
		"Connection timed out",
		"Connection refused",
	} {
		if strings.Contains(message, label) {
			return label
		}
	}

	return ""
}

// CheckoutFailureMessage formats status from the structured checkout result.
func CheckoutFailureMessage(job *batchv1.Job, result CheckoutResult) string {
	if len(result.SubmoduleFailures) > 0 {
		return submoduleCheckoutFailedMessage(result.SubmoduleFailures)
	}

	message := "Checkout failed"
	if job.Status.Failed > 0 {
		message = fmt.Sprintf("Checkout failed after %d attempt(s)", job.Status.Failed)
	}
	if result.Diagnostic != "" {
		message += ": " + result.Diagnostic
	}

	return message
}

// BuildCheckoutJob builds the authenticated fetch/reset operation used by
// bootstrap and sync. Its checkout container reports the commit through the
// termination message after Git and submodule operations succeed.
func BuildCheckoutJob(
	repository *repositoriesv1alpha1.Repository,
	jobName, runnerImage string,
	credential *configsv1alpha1.Credential,
) *batchv1.Job {
	auth := repositoryCheckoutAuth(credential)
	args := make([]string, 0, 9+len(auth.headerArgs))
	args = append(args,
		"-ceu",
		repositoryCheckoutScript,
		"repository-checkout",
		repository.Spec.Remote.URL,
		repository.Spec.Ref,
		string(repositorySubmoduleMode(repository)),
		string(repositorySubmoduleFailurePolicy(repository)),
		string(auth.mode),
		strconv.Itoa(len(auth.headerArgs)/2),
	)
	args = append(args, auth.headerArgs...)
	allowPrivilegeEscalation := false

	return &batchv1.Job{
		Name:      jobName,
		Namespace: repository.Namespace,
		Labels: map[string]string{
			repositoryManagedByLabel: repositoryManagedByValue,
			repositoryNameLabel:      repository.Name,
		},
		Spec: batchv1.JobSpec{
			BackoffLimit: new(RepositoryCheckoutBackoffLimit),
			PodFailurePolicy: &batchv1.PodFailurePolicy{
				Rules: []batchv1.PodFailurePolicyRule{{
					Action: batchv1.PodFailurePolicyActionFailJob,
					OnExitCodes: &batchv1.PodFailurePolicyOnExitCodesRequirement{
						ContainerName: new(RepositoryCheckoutContainer),
						Operator:      batchv1.PodFailurePolicyOnExitCodesOpIn,
						Values: []int32{
							RepositoryCheckoutExitUsage,
							RepositoryCheckoutExitSubmodules,
						},
					},
				}},
			},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{repositoryNameLabel: repository.Name}},
				Spec: corev1.PodSpec{
					RestartPolicy:   corev1.RestartPolicyNever,
					SecurityContext: podspec.AgentPodSecurityContext(),
					Containers: []corev1.Container{{
						Name:       RepositoryCheckoutContainer,
						Image:      runnerImage,
						Command:    []string{"sh"},
						Args:       args,
						WorkingDir: "/repository",
						// Only the explicit result file is safe to publish in Pod status.
						TerminationMessagePolicy: corev1.TerminationMessageReadFile,
						Env:                      append([]corev1.EnvVar{{Name: "HOME", Value: "/tmp"}}, auth.env...),
						VolumeMounts:             append([]corev1.VolumeMount{{Name: WorkerVolumeName, MountPath: WorkerMountPath}}, auth.mounts...),
						SecurityContext: &corev1.SecurityContext{
							AllowPrivilegeEscalation: &allowPrivilegeEscalation,
							Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{allCapabilitiesDrop}},
						},
					}},
					Volumes: append([]corev1.Volume{{
						Name: WorkerVolumeName,
						PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
							ClaimName: repository.Status.VolumeClaimName,
						},
					}}, auth.volumes...),
				},
			},
		},
	}
}

type repositoryCheckoutAuthentication struct {
	mode       checkoutAuthMode
	env        []corev1.EnvVar
	volumes    []corev1.Volume
	mounts     []corev1.VolumeMount
	headerArgs []string
}

func repositoryCheckoutAuth(credential *configsv1alpha1.Credential) repositoryCheckoutAuthentication {
	if credential == nil {
		return repositoryCheckoutAuthentication{mode: checkoutAuthModeNone}
	}

	auth := repositoryCheckoutAuthentication{}
	secretMode := k8spodspec.SecretFileMode
	addSecret := func(purpose string, reference configsv1alpha1.SecretKeyReference) string {
		volumeName := "credential-" + purpose
		path := repositoryCredentialRoot + "/" + purpose

		auth.volumes = append(auth.volumes, corev1.Volume{
			Name: volumeName,
			Secret: &corev1.SecretVolumeSource{
				SecretName:  reference.Name,
				Items:       []corev1.KeyToPath{{Key: reference.Key, Path: "value"}},
				DefaultMode: &secretMode,
			},
		})
		auth.mounts = append(auth.mounts, corev1.VolumeMount{
			Name: volumeName, MountPath: path, SubPath: "value", ReadOnly: true,
		})

		return path
	}

	switch credential.Spec.Type {
	case configsv1alpha1.CredentialTypeSSHPrivateKey:
		auth.mode = checkoutAuthModeSSH
		privateKeyPath := addSecret("ssh-private-key", credential.Spec.SSHPrivateKey.PrivateKeyRef)
		knownHostsPath := addSecret("ssh-known-hosts", credential.Spec.SSHPrivateKey.KnownHostsRef)
		auth.env = []corev1.EnvVar{
			{Name: RepositoryGitSSHCommand, Value: "ssh -i " + privateKeyPath + " -o UserKnownHostsFile=" + knownHostsPath + " -o IdentitiesOnly=yes"},
			{Name: "RC_GIT_SSH_PRIVATE_KEY_FILE", Value: privateKeyPath},
			{Name: "RC_GIT_SSH_KNOWN_HOSTS_FILE", Value: knownHostsPath},
		}
	case configsv1alpha1.CredentialTypeHTTPBasicAuth:
		auth.mode = checkoutAuthModeBasic
		passwordPath := addSecret("http-password", credential.Spec.HTTPBasicAuth.PasswordRef)
		auth.env = []corev1.EnvVar{{Name: "RC_GIT_USERNAME", Value: credential.Spec.HTTPBasicAuth.Username}, {Name: "RC_GIT_PASSWORD_FILE", Value: passwordPath}}
	case configsv1alpha1.CredentialTypeHTTPBearerToken:
		auth.mode = checkoutAuthModeBearer
		tokenPath := addSecret("http-token", credential.Spec.HTTPBearerToken.TokenRef)
		auth.env = []corev1.EnvVar{{Name: "RC_GIT_TOKEN_FILE", Value: tokenPath}}
	case configsv1alpha1.CredentialTypeHTTPHeaders:
		auth.mode = checkoutAuthModeHeaders

		for index, header := range credential.Spec.HTTPHeaders.Headers {
			path := addSecret("http-header-"+strconv.Itoa(index), header.ValueRef)
			auth.headerArgs = append(auth.headerArgs, header.Name, path)
		}
	default:
		auth.mode = checkoutAuthModeUnsupported
	}

	return auth
}

func repositorySubmoduleFailurePolicy(repository *repositoriesv1alpha1.Repository) repositoriesv1alpha1.RepositorySubmoduleFailurePolicy {
	if repository.Spec.Submodules == nil || repository.Spec.Submodules.FailurePolicy == "" {
		return repositoriesv1alpha1.RepositorySubmoduleFailurePolicyFail
	}

	return repository.Spec.Submodules.FailurePolicy
}

func repositorySubmoduleMode(repository *repositoriesv1alpha1.Repository) submoduleMode {
	if repository.Spec.Submodules == nil {
		return RepositorySubmoduleModeNone
	}

	if repository.Spec.Submodules.Recursive {
		return RepositorySubmoduleModeRecursive
	}

	return RepositorySubmoduleModeDirect
}

const repositoryCheckoutScript = `
remote="$1"
ref="$2"
submodule_mode="$3"
submodule_failure_policy="$4"
auth_mode="$5"
header_count="$6"
shift 6

case "$auth_mode" in
none)
  ;;
ssh)
  if [ -n "${RC_GIT_SSH_PRIVATE_KEY_FILE:-}" ]; then
    (umask 077 && mkdir -p "$HOME/.ssh" && chmod 0700 "$HOME/.ssh" && cp "$RC_GIT_SSH_PRIVATE_KEY_FILE" "$HOME/.ssh/id_key" && chmod 0600 "$HOME/.ssh/id_key")
    export GIT_SSH_COMMAND="ssh -i $HOME/.ssh/id_key -o UserKnownHostsFile=$RC_GIT_SSH_KNOWN_HOSTS_FILE -o IdentitiesOnly=yes"
  fi
  ;;
basic)
  export GIT_CONFIG_COUNT=1
  export GIT_CONFIG_KEY_0=credential.helper
  export GIT_CONFIG_VALUE_0='!f() { printf "username=%s\\npassword=%s\\n" "$RC_GIT_USERNAME" "$(cat "$RC_GIT_PASSWORD_FILE")"; }; f'
  ;;
bearer)
  token="$(cat "$RC_GIT_TOKEN_FILE")"
  export GIT_CONFIG_COUNT=1
  export GIT_CONFIG_KEY_0=http.extraHeader
  export GIT_CONFIG_VALUE_0="Authorization: Bearer $token"
  ;;
headers)
  index=0
  while [ "$index" -lt "$header_count" ]; do
    header_name="$1"
    header_file="$2"
    shift 2
    header_value="$(cat "$header_file")"
    export "GIT_CONFIG_KEY_$index=http.extraHeader"
    export "GIT_CONFIG_VALUE_$index=$header_name: $header_value"
    index=$((index + 1))
  done
  export GIT_CONFIG_COUNT="$header_count"
  ;;
*)
  echo "unsupported Repository Credential type" >&2
  exit 64
  ;;
esac

git config --global --add safe.directory /repository
git -C /repository init
git -C /repository config checkout.workers 8
git -C /repository config checkout.thresholdForParallelism 100
if git -C /repository remote get-url origin >/dev/null 2>&1; then
  git -C /repository remote set-url origin "$remote"
else
  git -C /repository remote add origin "$remote"
fi
# Fetch only the parent. On-demand submodule recursion would also fetch every
# gitlink recorded on any fetched branch, so one dropped commit on an unrelated
# branch would fail the sync. The update below fetches what the target records.
git -C /repository fetch --prune --recurse-submodules=no origin
git -C /repository remote set-head origin -a >/dev/null 2>&1 || true

if [ -n "$ref" ]; then
  case "$ref" in
  refs/heads/*)
    target="refs/remotes/origin/${ref#refs/heads/}"
    ;;
  refs/tags/*)
    target="$ref"
    ;;
  refs/*)
    git -C /repository fetch --recurse-submodules=no origin "$ref"
    target=FETCH_HEAD
    ;;
  *)
    target="$ref"
    ;;
  esac
else
  target="$(git -C /repository symbolic-ref --quiet refs/remotes/origin/HEAD || git -C /repository rev-parse FETCH_HEAD)"
fi

git -C /repository reset --hard "$target"
git -C /repository clean -ffdx
# Update each top-level submodule on its own so one result names every path
# that failed, for example because an upstream dropped the recorded commit.
failures=/repository/.git/rc-submodule-failures
rm -f "$failures"
case "$submodule_mode" in
none)
  ;;
direct|recursive)
  recursive=""
  if [ "$submodule_mode" = recursive ]; then
    recursive=--recursive
  fi
  git -C /repository submodule sync $recursive
  tab="$(printf '\t')"
  git -C /repository -c core.quotePath=false ls-files --stage | while IFS="$tab" read -r entry path; do
    case "$entry" in
    "160000 "*)
      ;;
    *)
      continue
      ;;
    esac
    gitlink="${entry#160000 }"
    gitlink="${gitlink%% *}"
    # Keep ssh and credential prompts off the ls-files stream.
    if ! git -C /repository submodule update --init $recursive -- "$path" </dev/null; then
      echo "warning: submodule $path could not be updated to $gitlink" >&2
      printf '%s %s\n' "$gitlink" "$path" >> "$failures"
    fi
  done
  ;;
*)
  echo "unsupported Repository submodule mode" >&2
  exit 64
  ;;
esac
commit="$(git -C /repository rev-parse --verify HEAD)"
printf '%s\n' "$commit"
{
  printf '%s\n' "$commit"
  if [ -s "$failures" ]; then
    head -n 20 "$failures" | sed 's/^/submodule-failed /'
  fi
} > /dev/termination-log
if [ -s "$failures" ] && [ "$submodule_failure_policy" != Continue ]; then
  rm -f "$failures"
  echo "submodules could not be updated; set spec.submodules.failurePolicy to Continue to keep the parent checkout usable" >&2
  exit 65
fi
rm -f "$failures"
`

var resolvedCommitPattern = regexp.MustCompile(`^(?:[a-f0-9]{40}|[a-f0-9]{64})$`)

func SubmoduleFailureMessage(failures []string) string {
	return fmt.Sprintf("%d submodule(s) could not be updated (the recorded commit may no longer exist upstream): %s",
		len(failures), strings.Join(failures, ", "))
}

// submoduleCheckoutFailedMessage explains a checkout that failurePolicy Fail
// stopped, and how to keep the parent usable instead.
func submoduleCheckoutFailedMessage(failures []string) string {
	return SubmoduleFailureMessage(failures) + "; set spec.submodules.failurePolicy to Continue to keep the parent checkout usable"
}
