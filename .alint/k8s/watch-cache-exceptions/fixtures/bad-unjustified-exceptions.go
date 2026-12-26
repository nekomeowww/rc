package fixtures

import "time"

// Minimal stand-ins for a phase-table reconcile framework.
type Observation struct{ Reason, Message string }

type Key struct{ Namespace, Name string }

type Pod struct {
	Name  string
	Ready bool
}

type Secret struct{ Data map[string][]byte }

type Sandbox struct {
	Namespace string
	Name      string
	Attempt   int
}

type pass struct {
	sandbox *Sandbox
	now     time.Time
}

func (p *pass) Object() *Sandbox                       { return p.sandbox }
func (p *pass) Now() time.Time                         { return p.now }
func (p *pass) RequeueAt(deadline time.Time)           {}
func (p *pass) WriteAhead(record string) error         { return nil }
func (p *pass) GetPod(key Key) (*Pod, error)           { return nil, nil }
func (p *pass) GetLiveSecret(key Key) (*Secret, error) { return nil, nil }
func (p *pass) Create(child any) error                 { return nil }

const podRecheck = 2 * time.Second

// observePod is the Observe step of the PodReady phase.
func observePod(s *pass) (Observation, error) {
	sandbox := s.Object()

	pod, err := s.GetPod(Key{Namespace: sandbox.Namespace, Name: sandbox.Name})
	if err != nil {
		return Observation{}, err
	}

	if pod == nil || !pod.Ready {
		// alint-expect: polls the Pod on a timer; the owned Pod's watch reports readiness
		s.RequeueAt(s.Now().Add(podRecheck))

		return Observation{Reason: "PodNotReady"}, nil
	}

	// alint-expect: uncached Secret read in an observation, with no irreversible act after it and no comment naming one
	secret, err := s.GetLiveSecret(Key{Namespace: sandbox.Namespace, Name: sandbox.Name + "-token"})
	if err != nil {
		return Observation{}, err
	}

	if secret == nil {
		return Observation{Reason: "TokenMissing"}, nil
	}

	return Observation{Reason: "Ready"}, nil
}

// startPod is the Act step of the PodReady phase.
func startPod(s *pass, rejected bool, retryAfter time.Duration) (Observation, error) {
	if rejected {
		// alint-expect: timed requeue with no NOTICE naming the deadline or unwatchable system it waits for
		s.RequeueAt(s.Now().Add(retryAfter))

		return Observation{Reason: "AdmissionRejected"}, nil
	}

	s.Object().Attempt++

	// alint-expect: mid-pass status write with no NOTICE naming the crash it prevents
	err := s.WriteAhead("attempt")
	if err != nil {
		return Observation{}, err
	}

	return Observation{Reason: "Starting"}, s.Create(&Pod{Name: s.Object().Name})
}

type Job struct{ Done bool }

func (p *pass) GetJob(key Key) (*Job, error) { return nil, nil }

// waitForJobLive is a live-read helper: its uncached reads are exempt, but a
// timer inside it is still judged.
func waitForJobLive(s *pass, key Key) (Observation, error) {
	job, err := s.GetJob(key)
	if err != nil {
		return Observation{}, err
	}

	if job == nil || !job.Done {
		// alint-expect: polls the Job on a timer inside a live-read helper; the Job watch reports completion
		s.RequeueAt(s.Now().Add(podRecheck))

		return Observation{Reason: "JobRunning"}, nil
	}

	return Observation{Reason: "JobDone"}, nil
}

type RetryError struct{ RetryAfter time.Duration }

func (e *RetryError) Error() string { return "retry" }

// requeueRetry maps a retry error to a requeue.
func requeueRetry(s *pass, err *RetryError) {
	// alint-expect: forwards a retry delay to a timed requeue with no NOTICE at the call or in the doc comment
	s.RequeueAt(s.Now().Add(err.RetryAfter))
}
