package theme

import "testing"

func TestJoinListLines(t *testing.T) {
	in := "Fix it:\n\n- a run that's in\n  progress must\n  not be killed\n  - a nested item\n- second\n\n```yaml\n- name: x\n  image: y\n```\nText\n  not a list\n"
	want := "Fix it:\n\n- a run that's in progress must not be killed\n  - a nested item\n- second\n\n```yaml\n- name: x\n  image: y\n```\nText\n  not a list\n"
	if got := joinListLines(in); got != want {
		t.Errorf("joinListLines() =\n%s\nwant\n%s", got, want)
	}
}
