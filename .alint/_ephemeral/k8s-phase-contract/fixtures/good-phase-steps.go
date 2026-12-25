package fixtures

// Minimal stand-ins for a phase-table reconcile framework and a domain
// package that renders Pods.
type GoodObservation struct{ Reason, Message string }

type GoodCondition struct{ Type, Status, Reason string }

type GoodPhase[S any] struct {
	Name    string
	Owns    string
	Needs   []string
	Handler any
}

// GoodObserveFunc adapts a function to the Observe step of a phase.
type GoodObserveFunc[S any] func(s S) (GoodObservation, error)

func (f GoodObserveFunc[S]) Observe(s S) (GoodObservation, error) { return f(s) }

// GoodActFunc adapts a function to the Act step of a housekeeping phase.
type GoodActFunc[S any] func(s S) (GoodObservation, error)

func (f GoodActFunc[S]) Act(s S) (GoodObservation, error) { return f(s) }

type GoodImage struct{ Ref, Digest string }

type GoodPod struct {
	Name  string
	Image string
}

type GoodWidgetStatus struct {
	Conditions []GoodCondition
	PodName    string
}

type GoodWidget struct {
	Name   string
	Image  string
	Status GoodWidgetStatus
}

type goodPass struct {
	widget *GoodWidget
	image  *GoodImage // set by observeGoodImage when the image resolves
	pod    *GoodPod   // the cached Pod, read once per pass
}

func (p *goodPass) Object() *GoodWidget                   { return p.widget }
func (p *goodPass) Create(child any) error                { return nil }
func (p *goodPass) Delete(child any) error                { return nil }
func (p *goodPass) GetLive(name string) (*GoodPod, error) { return nil, nil }

func resolveGoodImage(ref string) (*GoodImage, error) { return &GoodImage{Ref: ref}, nil }

// renderPod belongs to a domain package. It takes plain values.
func renderPod(name string, image *GoodImage) *GoodPod {
	return &GoodPod{Name: name, Image: image.Digest}
}

var goodPhases = []GoodPhase[*goodPass]{
	{Owns: "ImageResolved", Handler: GoodObserveFunc[*goodPass](observeGoodImage)},
	{Owns: "PodReady", Needs: []string{"ImageResolved"}, Handler: &GoodPodPhase{}},
	{Name: "PruneHistory", Handler: GoodActFunc[*goodPass](pruneHistory)},
}

// GoodPodPhase owns PodReady.
type GoodPodPhase struct{}

func observeGoodImage(s *goodPass) (GoodObservation, error) {
	image, err := resolveGoodImage(s.Object().Image)
	if err != nil {
		return GoodObservation{Reason: "ImageUnresolved", Message: err.Error()}, nil
	}

	s.image = image

	return GoodObservation{Reason: "Resolved"}, nil
}

func (p *GoodPodPhase) Observe(s *goodPass) (GoodObservation, error) {
	if s.pod == nil {
		return GoodObservation{Reason: "PodMissing"}, nil
	}

	s.Object().Status.PodName = s.pod.Name

	return GoodObservation{Reason: "Running"}, nil
}

// Act runs only when ImageResolved is healthy, so s.image is set.
func (p *GoodPodPhase) Act(s *goodPass) (GoodObservation, error) {
	widget := s.Object()
	desired := renderPod(widget.Name, s.image)

	err := createPod(s, desired)
	if err != nil {
		return GoodObservation{}, err
	}

	return GoodObservation{Reason: "Starting"}, nil
}

// createPod is part of the PodReady act step.
func createPod(s *goodPass, desired *GoodPod) error {
	existing, err := s.GetLive(desired.Name)
	if err != nil || existing != nil {
		return err
	}

	err = s.Create(desired)
	if err != nil {
		return err
	}

	s.Object().Status.PodName = desired.Name

	return nil
}

// pruneHistory is a housekeeping phase: it owns no condition.
func pruneHistory(s *goodPass) (GoodObservation, error) {
	if s.pod == nil {
		return GoodObservation{}, nil
	}

	return GoodObservation{}, s.Delete(&GoodPod{Name: s.pod.Name + "-old"})
}
