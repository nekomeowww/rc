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

package reconcilex

import (
	"errors"
	"fmt"
	"slices"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Reasons the runner writes on its own. A phase never needs to set them.
const (
	// ReasonBlocked is the reason of a condition whose phase could not act
	// because a condition it needs is not healthy, while its own observation
	// was not healthy either.
	ReasonBlocked = "Blocked"
	// ReasonNotObserved is the Ready reason while a condition that counts
	// toward Ready is missing or describes an older generation.
	ReasonNotObserved = "NotObserved"
	// ReasonReconcileError is the Ready reason when a pass ended with an
	// error before every phase ran, and no counted condition was unhealthy.
	ReasonReconcileError = "ReconcileError"
)

// NOTICE: Condition messages are capped so an error text from the API server
// cannot grow status without bound. 1024 runes matches AdmissionMessageLimit.
const conditionMessageLimit = 1024

// Polarity says which status of a condition is healthy.
type Polarity int

const (
	// TrueIsHealthy is the usual polarity, for example RuntimeReady=True.
	TrueIsHealthy Polarity = iota
	// FalseIsHealthy is the polarity of negative conditions, for example
	// Outdated=False or Suspended=False.
	FalseIsHealthy
)

// ConditionType declares one condition of an object kind. Polarity and
// CountsTowardReady are separate: a negative condition such as Outdated can
// stay out of Ready, and a negative condition such as Degraded can count.
type ConditionType struct {
	// Name is the condition type, for example "RuntimeReady".
	Name string
	// Polarity says whether True or False is healthy. The zero value is
	// TrueIsHealthy.
	Polarity Polarity
	// CountsTowardReady makes Ready copy this condition while it is not
	// healthy.
	CountsTowardReady bool
}

// ConditionSet is the whole condition vocabulary of one object kind. Ready is
// never owned by a phase: the runner derives it at the end of each pass.
type ConditionSet struct {
	// Ready is the derived condition type, usually "Ready".
	Ready string
	// ReadyReason is the reason of Ready=True.
	ReadyReason string
	// Types lists the owned conditions. Their order is the order in which
	// Ready looks for the first condition that is not healthy, so list a
	// condition before the conditions that need it.
	Types []*ConditionType
	// Retained lists conditions that no phase owns but that must stay in
	// status: one that the WithFinalizer hook sets, or one another controller writes on
	// this object. When the runner writes status, it removes every condition
	// that is neither Ready, in Types, nor in Retained, so a condition that an
	// older controller version wrote does not stay forever.
	Retained []string
}

// IsHealthy reports whether c is healthy for its declared polarity. An
// undeclared or Unknown condition is not healthy.
func (s *ConditionSet) IsHealthy(c metav1.Condition) bool {
	t, ok := s.find(c.Type)
	if !ok {
		return false
	}

	switch c.Status {
	case metav1.ConditionTrue:
		return t.Polarity == TrueIsHealthy
	case metav1.ConditionFalse:
		return t.Polarity == FalseIsHealthy
	default:
		return false
	}
}

// DeriveReady returns the Ready condition for conds.
//
// Ready copies the reason and message of the first counted condition, in
// declaration order, that is not healthy: False when that condition is
// unhealthy, Unknown when it is Unknown, missing, or older than generation.
// When every counted condition is healthy, Ready is True only if complete is
// true, meaning every phase of the pass ran; otherwise it is Unknown with
// ReasonReconcileError and passErr's message.
func (s *ConditionSet) DeriveReady(conds []metav1.Condition, generation int64, complete bool, passErr error) metav1.Condition {
	ready := metav1.Condition{
		Type:               s.Ready,
		Status:             metav1.ConditionTrue,
		Reason:             s.ReadyReason,
		ObservedGeneration: generation,
	}

	for _, t := range s.Types {
		if !t.CountsTowardReady {
			continue
		}

		cond := meta.FindStatusCondition(conds, t.Name)
		switch {
		case cond == nil:
			ready.Status = metav1.ConditionUnknown
			ready.Reason = ReasonNotObserved
			ready.Message = fmt.Sprintf("Condition %s has not been observed", t.Name)

			return ready
		case cond.ObservedGeneration != generation:
			ready.Status = metav1.ConditionUnknown
			ready.Reason = ReasonNotObserved
			ready.Message = fmt.Sprintf("Condition %s has not observed generation %d", t.Name, generation)

			return ready
		case s.IsHealthy(*cond):
			continue
		case cond.Status == metav1.ConditionUnknown:
			ready.Status = metav1.ConditionUnknown
		default:
			ready.Status = metav1.ConditionFalse
		}

		ready.Reason = cond.Reason
		ready.Message = cond.Message

		return ready
	}

	if !complete {
		ready.Status = metav1.ConditionUnknown
		ready.Reason = ReasonReconcileError
		ready.Message = "The last pass did not finish"

		if passErr != nil {
			ready.Message = trimMessage("The last pass did not finish: " + passErr.Error())
		}
	}

	return ready
}

// find returns the declared type named name. A nil set declares nothing, so
// Validate can report a nil set without panicking.
func (s *ConditionSet) find(name string) (*ConditionType, bool) {
	if s == nil {
		return nil, false
	}

	i := slices.IndexFunc(s.Types, func(t *ConditionType) bool { return t != nil && t.Name == name })
	if i < 0 {
		return nil, false
	}

	return s.Types[i], true
}

func (s *ConditionSet) validate() error {
	if s == nil {
		return errors.New("condition set is nil")
	}

	var errs []error

	if s.Ready == "" {
		errs = append(errs, errors.New("condition set: Ready type is empty"))
	}

	if s.ReadyReason == "" {
		errs = append(errs, errors.New("condition set: ReadyReason is empty"))
	}

	seen := map[string]bool{}
	for i, t := range s.Types {
		if t == nil {
			errs = append(errs, fmt.Errorf("condition set: condition type %d is nil", i))
			continue
		}

		switch {
		case t.Name == "":
			errs = append(errs, errors.New("condition set: a condition type has an empty name"))
		case t.Name == s.Ready:
			errs = append(errs, fmt.Errorf("condition set: %s is derived and must not be declared", t.Name))
		case seen[t.Name]:
			errs = append(errs, fmt.Errorf("condition set: %s is declared twice", t.Name))
		}

		if t.Polarity != TrueIsHealthy && t.Polarity != FalseIsHealthy {
			errs = append(errs, fmt.Errorf("condition set: %s has an unknown polarity %d", t.Name, t.Polarity))
		}

		seen[t.Name] = true
	}

	retained := map[string]bool{}
	for _, name := range s.Retained {
		switch {
		case name == "":
			errs = append(errs, errors.New("condition set: a retained condition has an empty name"))
		case name == s.Ready:
			errs = append(errs, fmt.Errorf("condition set: %s is derived and must not be retained", name))
		case seen[name]:
			errs = append(errs, fmt.Errorf("condition set: %s is declared and retained", name))
		case retained[name]:
			errs = append(errs, fmt.Errorf("condition set: %s is retained twice", name))
		}

		retained[name] = true
	}

	return errors.Join(errs...)
}

// removeUndeclared deletes from conds every condition that is neither Ready,
// declared, nor retained.
func (s *ConditionSet) removeUndeclared(conds *[]metav1.Condition) {
	*conds = slices.DeleteFunc(*conds, func(c metav1.Condition) bool {
		if c.Type == s.Ready || slices.Contains(s.Retained, c.Type) {
			return false
		}

		_, declared := s.find(c.Type)

		return !declared
	})
}

// build turns an observation of condType into a condition with the status
// that the declared polarity implies.
func (s *ConditionSet) build(condType string, obs Observation, generation int64) metav1.Condition {
	polarity := TrueIsHealthy
	if t, ok := s.find(condType); ok {
		polarity = t.Polarity
	}

	var status metav1.ConditionStatus

	switch obs.health {
	case healthHealthy:
		status = metav1.ConditionTrue
		if polarity == FalseIsHealthy {
			status = metav1.ConditionFalse
		}
	case healthUnhealthy:
		status = metav1.ConditionFalse
		if polarity == FalseIsHealthy {
			status = metav1.ConditionTrue
		}
	case healthUnknown, healthUnset:
		status = metav1.ConditionUnknown
	}

	return metav1.Condition{
		Type:               condType,
		Status:             status,
		Reason:             obs.reason,
		Message:            trimMessage(obs.message),
		ObservedGeneration: generation,
	}
}

func trimMessage(message string) string {
	runes := []rune(message)
	if len(runes) <= conditionMessageLimit {
		return message
	}

	return string(runes[:conditionMessageLimit-3]) + "..."
}

type health int

const (
	healthUnset health = iota
	healthHealthy
	healthUnhealthy
	healthUnknown
)

// Observation is what a phase saw, in terms of health rather than True or
// False. The condition set turns it into a condition status by polarity. The
// zero Observation means "nothing new" when an Act step returns it.
type Observation struct {
	health  health
	reason  string
	message string
}

// Healthy reports a healthy observation with reason and a formatted message.
func Healthy(reason, format string, args ...any) Observation {
	return Observation{
		health:  healthHealthy,
		reason:  reason,
		message: fmt.Sprintf(format, args...),
	}
}

// Unhealthy reports an observation that is not healthy, such as a Pod that is
// still pending or a spec that cannot be resolved.
func Unhealthy(reason, format string, args ...any) Observation {
	return Observation{
		health:  healthUnhealthy,
		reason:  reason,
		message: fmt.Sprintf(format, args...),
	}
}

// Unknown reports that the phase could not tell, for example because a
// system it reads did not answer.
func Unknown(reason, format string, args ...any) Observation {
	return Observation{
		health:  healthUnknown,
		reason:  reason,
		message: fmt.Sprintf(format, args...),
	}
}

// IsZero reports whether o is the zero Observation.
func (o Observation) IsZero() bool {
	return o.health == healthUnset
}

// IsHealthy reports whether o was built with Healthy.
func (o Observation) IsHealthy() bool {
	return o.health == healthHealthy
}

// Reason returns the condition reason of o.
func (o Observation) Reason() string {
	return o.reason
}

// Message returns the condition message of o.
func (o Observation) Message() string {
	return o.message
}
