package fixtures

// Minimal stand-ins for a phase-table reconcile framework and a domain
// package that renders Pods.
type Observation struct{ Reason, Message string }

type Condition struct{ Type, Status, Reason string }

type Phase[S any] struct {
	Owns    string
	Needs   []string
	Observe func(S) (Observation, error)
	Act     func(S) (Observation, error)
}

type Image struct{ Ref, Digest string }

type Pod struct {
	Name  string
	Image string
}

type ConfigMap struct {
	Name string
	Data map[string]string
}

type WidgetStatus struct {
	Conditions []Condition
	PodName    string
}

type Widget struct {
	Name   string
	Image  string
	Status WidgetStatus
}

type pass struct {
	widget *Widget
	image  *Image // set by observeImage when the image resolves
	pod    *Pod
}

func (p *pass) Object() *Widget                 { return p.widget }
func (p *pass) Create(child any) error          { return nil }
func (p *pass) Apply(actual, desired any) error { return nil }
func (p *pass) WriteAhead(record string) error  { return nil }

func resolveImage(ref string) (*Image, error) { return &Image{Ref: ref}, nil }

func setCondition(conds *[]Condition, c Condition) { *conds = append(*conds, c) }

// ensurePod is a helper of a domain package.
func ensurePod(s *pass, desired *Pod, record func(name string) error) error {
	if err := s.Create(desired); err != nil {
		return err
	}

	return record(desired.Name)
}

var phases = []Phase[*pass]{
	{Owns: "ImageResolved", Observe: observeImage},
	{Owns: "PodReady", Observe: observePod, Act: startPod},
}

func observeImage(s *pass) (Observation, error) {
	image, err := resolveImage(s.Object().Image)
	if err != nil {
		return Observation{Reason: "ImageUnresolved", Message: err.Error()}, nil
	}

	s.image = image

	// alint-expect: the Observe step of ImageResolved writes a ConfigMap; observation must not change the cluster
	err = s.Create(&ConfigMap{Name: s.Object().Name + "-image", Data: map[string]string{"digest": image.Digest}})
	if err != nil {
		return Observation{}, err
	}

	return Observation{Reason: "Resolved"}, nil
}

func observePod(s *pass) (Observation, error) {
	if s.pod == nil {
		return Observation{Reason: "PodMissing"}, nil
	}

	return Observation{Reason: "Running"}, nil
}

func startPod(s *pass) (Observation, error) {
	widget := s.Object()

	// alint-expect: PodReady's Act uses s.image from the ImageResolved phase, but the table lists no Needs on ImageResolved
	desired := &Pod{Name: widget.Name, Image: s.image.Digest}

	// alint-expect: PodReady's Act sets the ImageResolved condition, which another phase owns
	setCondition(&widget.Status.Conditions, Condition{Type: "ImageResolved", Status: "True", Reason: "Pinned"})

	// alint-expect: passes the pass and a callback that writes status into a domain helper
	err := ensurePod(s, desired, func(name string) error {
		widget.Status.PodName = name
		return s.WriteAhead("Pod name")
	})
	if err != nil {
		return Observation{}, err
	}

	return Observation{Reason: "Starting"}, nil
}
