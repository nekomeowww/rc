package fixtures

import "time"

// Minimal stand-ins for a phase-table reconcile framework.
type GoodObservation struct{ Reason, Message string }

type GoodKey struct{ Namespace, Name string }

type GoodPod struct {
	Name  string
	Ready bool
}

type GoodPVC struct{ Name string }

type GoodSandbox struct {
	Namespace string
	Name      string
	Attempt   int
	IdleSince time.Time
}

type goodPass struct {
	sandbox *GoodSandbox
	now     time.Time
}

func (p *goodPass) Object() *GoodSandbox                     { return p.sandbox }
func (p *goodPass) Now() time.Time                           { return p.now }
func (p *goodPass) RequeueAt(deadline time.Time)             {}
func (p *goodPass) WriteAhead(record string) error           { return nil }
func (p *goodPass) GetPod(key GoodKey) (*GoodPod, error)     { return nil, nil }
func (p *goodPass) GetLivePod(key GoodKey) (*GoodPod, error) { return nil, nil }
func (p *goodPass) Create(child any) error                   { return nil }
func (p *goodPass) Delete(child any) error                   { return nil }

const idleTimeout = 30 * time.Minute

// observeGoodPod is the Observe step of the PodReady phase. The owned Pod's
// watch starts the next pass when the Pod changes.
func observeGoodPod(s *goodPass) (GoodObservation, error) {
	sandbox := s.Object()

	pod, err := s.GetPod(GoodKey{Namespace: sandbox.Namespace, Name: sandbox.Name})
	if err != nil {
		return GoodObservation{}, err
	}

	if pod == nil || !pod.Ready {
		return GoodObservation{Reason: "PodNotReady"}, nil
	}

	return GoodObservation{Reason: "Ready"}, nil
}

// suspendIdle is the Act step of the Suspended phase.
func suspendIdle(s *goodPass, home *GoodPVC) (GoodObservation, error) {
	sandbox := s.Object()

	deadline := sandbox.IdleSince.Add(idleTimeout)
	if s.Now().Before(deadline) {
		// NOTICE: the idle timeout is a deadline that no watch reports.
		s.RequeueAt(deadline)

		return GoodObservation{Reason: "Active"}, nil
	}

	key := GoodKey{Namespace: sandbox.Namespace, Name: sandbox.Name}

	// NOTICE: deleting the home volume is irreversible, so confirm outside
	// the cache that no Pod still mounts it.
	pod, err := s.GetLivePod(key)
	if err != nil {
		return GoodObservation{}, err
	}

	if pod != nil {
		return GoodObservation{Reason: "WaitingForPod"}, nil
	}

	return GoodObservation{Reason: "Suspended"}, s.Delete(home)
}

// startGoodPod is the Act step of the PodReady phase.
func startGoodPod(s *goodPass) (GoodObservation, error) {
	s.Object().Attempt++

	// NOTICE: the attempt number exists only on status. A crash after the
	// create and before the end of the pass would start attempt 1 again.
	err := s.WriteAhead("attempt")
	if err != nil {
		return GoodObservation{}, err
	}

	return GoodObservation{Reason: "Starting"}, s.Create(&GoodPod{Name: s.Object().Name})
}

// closeAdmission closes the admission fence on the object's annotations.
// The optimistic lock makes the patch a compare-and-swap.
func closeAdmission(s *goodPass, patchAnnotations func(s *goodPass, key, value string) error) error {
	return patchAnnotations(s, "example.com/admission", "closed")
}

// pollAgent waits for the in-Pod agent. lifecyclePollInterval is declared
// next to the other controller constants.
func pollAgent(s *goodPass, reachable bool) GoodObservation {
	if !reachable {
		// NOTICE: the in-Pod agent is an RPC server that cannot be watched.
		s.RequeueAt(s.Now().Add(lifecyclePollInterval))

		return GoodObservation{Reason: "AgentStarting"}
	}

	return GoodObservation{Reason: "AgentReady"}
}

// buildOutcome reads the result of a succeeded build Pod from its log, which
// has no cached form.
func buildOutcome(s *goodPass, readLog func(pod *GoodPod) (string, error)) (string, error) {
	sandbox := s.Object()

	pod, err := s.GetPod(GoodKey{Namespace: sandbox.Namespace, Name: sandbox.Name + "-build"})
	if err != nil || pod == nil {
		return "", err
	}

	return readLog(pod)
}
