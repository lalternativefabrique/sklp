package plan

import "testing"

func TestLocalImageGone(t *testing.T) {
	orig := localImageInstalled
	t.Cleanup(func() { localImageInstalled = orig })
	installed := map[string]bool{"bench/a:t1": true}
	localImageInstalled = func(ref string) bool { return installed[ref] }
	for _, c := range []struct {
		name string
		step CIStep
		want bool
	}{
		{"local image still there", CIStep{StepKind: KindCIStepPublish, Publish: &PublishSpec{Image: "bench/a", Tag: "t1"}}, false},
		{"local image removed", CIStep{StepKind: KindCIStepPublish, Publish: &PublishSpec{Image: "bench/b", Tag: "t1"}}, true},
		{"pushed image is not checked", CIStep{StepKind: KindCIStepPublish, Publish: &PublishSpec{Image: "bench/b", Tag: "t1", Push: true}}, false},
		{"shell step", CIStep{}, false},
	} {
		if got := localImageGone(c.step); got != c.want {
			t.Errorf("%s: got %v", c.name, got)
		}
	}
}
