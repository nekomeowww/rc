// Package devcontainer models Dev Container configuration
// (https://containers.dev/implementors/json_reference/) and Dev Container
// Features (https://containers.dev/implementors/features/).
//
// Config is a parsed devcontainer.json with the Features it lists. Feature
// is one Feature reference with its options and, once fetched, its
// devcontainer-feature.json metadata; it resolves its install options to
// environment variables, and ComputeInstallOrder orders Features by
// installsAfter and dependsOn. The package describes the formats only:
// converting a Config to an EnvSpec is envspec.NewFromDevcontainer, and
// running a Feature's install script belongs to the builder.
//
// NOTICE: the documents are decoded into the models of DevPod's
// pkg/devcontainer/config, taken from the maintained fork
// github.com/skevetter/devpod (MPL-2.0, see its LICENSE file), used
// unmodified as a module dependency. The original github.com/loft-sh/devpod
// has published no release since v0.6.15. Switch back if loft-sh releases
// again, or to an official containers.dev Go library if one appears.
package devcontainer
