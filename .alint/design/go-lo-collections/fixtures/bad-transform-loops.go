package fixtures

type Container struct {
	Name  string
	Image string
	Init  bool
}

func containerNames(containers []Container) []string {
	names := make([]string, 0, len(containers))
	for _, c := range containers { // alint-expect: loop only maps each element; use lo.Map
		names = append(names, c.Name)
	}

	return names
}

func initContainers(containers []Container) []Container {
	var out []Container
	for _, c := range containers { // alint-expect: loop only filters; use lo.Filter
		if c.Init {
			out = append(out, c)
		}
	}

	return out
}

func labelKeys(labels map[string]string) []string {
	keys := make([]string, 0, len(labels))
	for k := range labels { // alint-expect: loop only collects map keys; use lo.Keys
		keys = append(keys, k)
	}

	return keys
}

func byImage(containers []Container) map[string][]Container {
	groups := make(map[string][]Container)
	for _, c := range containers { // alint-expect: loop only groups by a key; use lo.GroupBy
		groups[c.Image] = append(groups[c.Image], c)
	}

	return groups
}

func allInit(containers []Container) bool {
	ok := true
	for _, c := range containers { // alint-expect: loop only computes "all match"; use lo.EveryBy
		if !c.Init {
			ok = false
		}
	}

	return ok
}
