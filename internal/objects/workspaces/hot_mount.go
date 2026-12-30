package workspaces

import (
	"crypto/sha256"
	"encoding/hex"
	"path"
	"slices"
	"strings"

	"github.com/samber/lo"
	"golang.org/x/exp/collection/set"
	corev1 "k8s.io/api/core/v1"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/common/hotmount"
	worktreeobj "github.com/nekomeowww/rc/internal/objects/repositories/worktree"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/holdset"
)

// carrierNameMaxLength keeps a carrier Pod name a DNS-1123 label, so it is
// also a valid host name.
const carrierNameMaxLength = 63

func validateHotMountPaths(mounts []workspacesv1alpha1.WorkspaceMount) (string, string) {
	for index, mount := range mounts {
		if mount.Name == hotmount.WorkspaceVolume || mount.Name == hotmount.RootsVolume {
			return "ReservedMountName", "Mount name " + mount.Name + " is reserved for hot Worktree mounts"
		}

		if mount.WorktreeRef == nil {
			continue
		}

		if path.Clean(mount.Path) != mount.Path {
			return "InvalidHotMountPath", "Hot Worktree mount " + mount.Name + " has a non-canonical path"
		}

		for otherIndex, other := range mounts {
			if index == otherIndex {
				continue
			}

			if mount.Path == other.Path || strings.HasPrefix(mount.Path, other.Path+"/") || strings.HasPrefix(other.Path, mount.Path+"/") {
				return "OverlappingMountPaths", "Mount paths " + mount.Path + " and " + other.Path + " overlap"
			}
		}
	}

	return "", ""
}

// ToWire returns the desired hot mount of m on the wire. Carrier and Volume
// stay empty; PlanHotMounts fills them.
func (m HotWorktreeMount) ToWire() hotmount.Mount {
	subPath := m.SubPath
	if subPath == "." {
		// A Worktree that reports no path below the Repository root resolves
		// to the PVC root, which the wire form spells as no sub path.
		subPath = ""
	}

	return hotmount.Mount{
		Name:      m.Name,
		Worktree:  m.Worktree,
		ClaimName: m.ClaimName,
		Path:      m.Path,
		SubPath:   subPath,
		ReadOnly:  m.ReadOnly,
	}
}

// HotMountCarrier is one planned carrier Pod: its name and the sorted
// Worktree PVCs it references.
type HotMountCarrier struct {
	Name   string
	Claims []string
}

// HotMountCarrierName returns the carrier Pod name of workspaceName for the
// claim set claims: <workspace>-hot-<hash of the sorted claims>, with the
// Workspace part shortened so the name stays a DNS-1123 label. Equal claim
// sets give equal names, so the name of the current carrier says which
// claims it holds.
func HotMountCarrierName(workspaceName string, claims []string) string {
	sorted := slices.Sorted(slices.Values(claims))
	sum := sha256.Sum256([]byte(strings.Join(sorted, "\x00")))
	suffix := "-hot-" + hex.EncodeToString(sum[:5])
	prefix := strings.TrimRight(workspaceName[:min(len(workspaceName), carrierNameMaxLength-len(suffix))], "-.")

	return prefix + suffix
}

// PlanHotMountCarriers groups claims into carrier Pods (ADR 0018): one
// carrier holds every ReadWriteOnce and ReadWriteMany claim, and each claim
// in dedicated, a ReadWriteOncePod claim that only one Pod can reference,
// gets a carrier of its own. Carriers are sorted by name.
func PlanHotMountCarriers(workspaceName string, claims []string, dedicated set.Set[string]) []HotMountCarrier {
	unique := slices.Compact(slices.Sorted(slices.Values(claims)))
	shared, own := lo.FilterReject(unique, func(claim string, _ int) bool {
		return !dedicated.Contains(claim)
	})

	carriers := lo.Map(own, func(claim string, _ int) HotMountCarrier {
		return HotMountCarrier{
			Name:   HotMountCarrierName(workspaceName, []string{claim}),
			Claims: []string{claim},
		}
	})
	if len(shared) > 0 {
		carriers = append(carriers, HotMountCarrier{
			Name:   HotMountCarrierName(workspaceName, shared),
			Claims: shared,
		})
	}

	slices.SortFunc(carriers, func(left, right HotMountCarrier) int {
		return strings.Compare(left.Name, right.Name)
	})

	return carriers
}

// HotMountInput is what PlanHotMounts decides from.
type HotMountInput struct {
	// WorkspaceName names the carriers.
	WorkspaceName string
	// Planned are the hot mounts the Workspace Plan wants.
	Planned []HotWorktreeMount
	// Current are the mounts in the desired annotation of the runtime Pod.
	Current []hotmount.Mount
	// Conditions are the runtime Pod conditions, where rc-node reports each
	// mount.
	Conditions []corev1.PodCondition
	// Active reports whether Workspace processes run. An attached mount is
	// detached only while none do.
	Active bool
	// Dedicated lists the ReadWriteOncePod claims.
	Dedicated set.Set[string]
	// CarrierVolume names the volume of a claim in its carrier.
	CarrierVolume func(claim string) string
}

// HotMountPlan is the next desired state of the hot mounts of one runtime
// Pod.
type HotMountPlan struct {
	// Desired is the next value of the desired annotation.
	Desired hotmount.Desired
	// Carriers are the carriers Desired needs.
	Carriers []HotMountCarrier
	// Blocked is nil when every planned mount is attached and no other mount
	// remains. Otherwise it says what the mounts wait for.
	Blocked *conditions.BlockedError
}

// PlanHotMounts computes the next desired hot mounts of a runtime Pod from
// the Workspace Plan, the current annotation, and the mount conditions
// rc-node reported (ADR 0018):
//
//   - a planned mount that is already in the annotation stays;
//   - a mount that is no longer planned is marked Detach, but an attached
//     mount only while no Workspace process runs; it leaves the annotation,
//     and its claim leaves the carriers, once rc-node reports it Released;
//   - a planned mount that collides in name or path with a mount that is
//     still detaching waits for it;
//   - every mount names the carrier and volume that hold its claim.
//
// It is pure: the caller writes the annotation and converges the carriers.
func PlanHotMounts(in HotMountInput) HotMountPlan {
	planned := lo.SliceToMap(in.Planned, func(mount HotWorktreeMount) (string, hotmount.Mount) {
		wire := mount.ToWire()
		return wire.Signature(), wire
	})
	conditionsByType := lo.SliceToMap(in.Conditions, func(condition corev1.PodCondition) (string, corev1.PodCondition) {
		return string(condition.Type), condition
	})

	var blockers hotMountBlockers

	next := make([]hotmount.Mount, 0, len(in.Current)+len(in.Planned))
	kept := make(set.Set[string])

	for _, current := range in.Current {
		signature := current.Signature()
		if _, wanted := planned[signature]; wanted {
			current.Detach = false
			next = append(next, current)

			kept.Insert(signature)

			continue
		}

		condition, reported := conditionsByType[current.ConditionType()]

		switch {
		case current.Detach && reported && condition.Reason == hotmount.ReasonReleased:
			// The claim leaves the carriers with the entry.
			continue
		case !current.Detach && in.Active && everAttached(condition, reported):
			blockers.add(hotUnmountBlocked, conditions.Block(ReasonHotUnmountBlocked, "Stop active Workspace processes before removing Worktree mount "+current.Name))
		case reported && condition.Reason == hotmount.ReasonBusy:
			current.Detach = true
			blockers.add(hotUnmountBlocked, conditions.Block(ReasonHotUnmountBlocked, "Worktree mount "+current.Name+" is still in use: "+condition.Message))
		default:
			current.Detach = true
			blockers.add(hotMountConverging, conditions.Block(ReasonUnmounting, "Hot Worktree mount "+current.Name+" is detaching"))
		}

		next = append(next, current)
	}

	for _, mount := range in.Planned {
		wire := mount.ToWire()
		if kept.Contains(wire.Signature()) {
			continue
		}

		if collides(next, wire) {
			blockers.add(hotMountConverging, conditions.Block(ReasonUnmounting, "Hot Worktree mount "+wire.Name+" waits for the mount it replaces to detach"))
			continue
		}

		next = append(next, wire)
	}

	slices.SortFunc(next, func(left, right hotmount.Mount) int { return strings.Compare(left.Name, right.Name) })

	carriers := PlanHotMountCarriers(in.WorkspaceName, lo.Map(next, func(mount hotmount.Mount, _ int) string { return mount.ClaimName }), in.Dedicated)
	carrierOf := make(map[string]string, len(next))

	for _, carrier := range carriers {
		for _, claim := range carrier.Claims {
			carrierOf[claim] = carrier.Name
		}
	}

	for index := range next {
		next[index].Carrier = carrierOf[next[index].ClaimName]
		next[index].Volume = in.CarrierVolume(next[index].ClaimName)

		if next[index].Detach {
			continue
		}

		condition, reported := conditionsByType[next[index].ConditionType()]

		switch {
		case reported && condition.Status == corev1.ConditionTrue && condition.Reason == hotmount.ReasonAttached:
		case reported && condition.Reason == hotmount.ReasonFailed:
			blockers.add(hotMountFailed, conditions.Block(ReasonHotMountFailed, "Hot Worktree mount "+next[index].Name+" failed: "+condition.Message))
		default:
			blockers.add(hotMountConverging, conditions.Block(ReasonMounting, "Hot Worktree mount "+next[index].Name+" is attaching"))
		}
	}

	return HotMountPlan{
		Desired:  hotmount.Desired{Mounts: next},
		Carriers: carriers,
		Blocked:  blockers.blocked,
	}
}

// ObserveHotMounts reports, from the cached runtime Pod alone, what the hot
// mounts of planned wait for, or nil when every planned mount is attached and
// no other mount remains on the Pod. It ignores the carriers, which
// HotMounter.Sync converges.
func ObserveHotMounts(pod *corev1.Pod, planned []HotWorktreeMount, active bool) *conditions.BlockedError {
	if pod == nil {
		if len(planned) == 0 {
			return nil
		}

		return conditions.Block(ReasonStarting, "Workspace runtime Pod is starting")
	}

	current, err := hotmount.Decode(pod.Annotations[hotmount.DesiredAnnotation])
	if err != nil {
		return conditions.Block(ReasonHotMountConflict, "Workspace runtime Pod has an unreadable hot-mount annotation: "+err.Error())
	}

	return PlanHotMounts(HotMountInput{
		Planned:       planned,
		Current:       current.Mounts,
		Conditions:    pod.Status.Conditions,
		Active:        active,
		CarrierVolume: func(string) string { return "" },
	}).Blocked
}

// ObserveHotMountsByName reports, without a Workspace Plan, whether the
// cached runtime Pod has an attached hot mount for each of names and no
// other mount. It answers only true or false: a Pod that shows anything
// else needs the plan to say why.
func ObserveHotMountsByName(pod *corev1.Pod, names []string) bool {
	if pod == nil {
		return false
	}

	current, err := hotmount.Decode(pod.Annotations[hotmount.DesiredAnnotation])
	if err != nil || len(current.Mounts) != len(names) {
		return false
	}

	wanted := set.Of(names...)

	return lo.EveryBy(current.Mounts, func(mount hotmount.Mount) bool {
		condition, found := lo.Find(pod.Status.Conditions, func(condition corev1.PodCondition) bool {
			return string(condition.Type) == mount.ConditionType()
		})

		return wanted.Contains(mount.Name) && !mount.Detach && found &&
			condition.Status == corev1.ConditionTrue && condition.Reason == hotmount.ReasonAttached
	})
}

// everAttached reports whether a mount condition says the mount may be
// visible to Workspace processes. A mount that rc-node never attached, or
// failed to attach, can be detached while processes run.
func everAttached(condition corev1.PodCondition, reported bool) bool {
	return !reported || (condition.Reason != hotmount.ReasonAttaching && condition.Reason != hotmount.ReasonFailed)
}

// collides reports whether mount has the name of a mount in mounts or a path
// that overlaps one.
func collides(mounts []hotmount.Mount, mount hotmount.Mount) bool {
	return slices.ContainsFunc(mounts, func(other hotmount.Mount) bool {
		return other.Name == mount.Name ||
			other.Path == mount.Path ||
			strings.HasPrefix(mount.Path, other.Path+"/") ||
			strings.HasPrefix(other.Path, mount.Path+"/")
	})
}

// Blocker severities: the most severe blocker becomes the MountsReady
// reason.
const (
	hotMountConverging = iota
	hotUnmountBlocked
	hotMountFailed
)

type hotMountBlockers struct {
	severity int
	blocked  *conditions.BlockedError
}

func (b *hotMountBlockers) add(severity int, blocked *conditions.BlockedError) {
	if b.blocked == nil || severity > b.severity {
		b.severity, b.blocked = severity, blocked
	}
}

// ReasonWorktreeInUse reports that another writer holds a Worktree this
// Workspace mounts writable. rcctl mount returns before admission, so this
// condition is where a writer conflict surfaces.
const ReasonWorktreeInUse = "WorktreeInUse"

// WorktreeModes returns the holder mode each mounted Worktree needs.
func WorktreeModes(resolved *ResolvedWorkspace) map[string]holdset.Mode {
	modes := make(map[string]holdset.Mode, len(resolved.WorktreeMounts))
	for _, worktree := range resolved.WorktreeMounts {
		modes[worktree.Name] = worktreeobj.Read
	}

	for _, claim := range resolved.WriteClaims {
		modes[claim.Worktree] = worktreeobj.Write
	}

	return modes
}
