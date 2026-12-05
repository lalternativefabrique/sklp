package imagebuild

import (
	"reflect"
	"testing"
)

func TestParse_HeredocBodies(t *testing.T) {
	df, err := Parse("FROM alpine\nRUN <<EOF\necho $A\necho b\nEOF\nCOPY <<-'ONE' <<TWO /etc/\n\tone $A\n\tONE\ntwo\nTWO\nRUN echo after\n")
	if err != nil {
		t.Fatal(err)
	}
	ins := df.Stages[0].Instructions
	if len(ins) != 3 {
		t.Fatalf("want 3 instructions, got %d: %+v", len(ins), ins)
	}
	if want := []Heredoc{{Name: "EOF", Body: "echo $A\necho b\n", Expand: true}}; !reflect.DeepEqual(ins[0].Heredocs, want) {
		t.Errorf("RUN heredocs = %+v", ins[0].Heredocs)
	}
	want := []Heredoc{{Name: "ONE", Body: "one $A\n"}, {Name: "TWO", Body: "two\n", Expand: true}}
	if !reflect.DeepEqual(ins[1].Heredocs, want) {
		t.Errorf("COPY heredocs = %+v", ins[1].Heredocs)
	}
	if ins[2].Args != "echo after" || ins[2].Line != 11 {
		t.Errorf("instruction after heredocs = %+v", ins[2])
	}
}

func TestParse_HereStringIsNotAHeredoc(t *testing.T) {
	df, err := Parse("FROM alpine\nRUN cat <<<\"x\" && echo $((1<<2))\nRUN true\n")
	if err != nil {
		t.Fatal(err)
	}
	if ins := df.Stages[0].Instructions; len(ins) != 2 || ins[0].Heredocs != nil {
		t.Fatalf("got %+v", ins)
	}
}

func TestParseShellAndExecForms(t *testing.T) {
	sh, err := ParseShell(`["/bin/bash", "-o", "pipefail", "-c"]`)
	if err != nil || len(sh) != 4 {
		t.Fatalf("ParseShell = %v, %v", sh, err)
	}
	if _, err := ParseShell("/bin/bash -c"); err == nil {
		t.Error("SHELL in shell form must be refused")
	}
	if got := ParseExecShell("node server.js", sh); !reflect.DeepEqual(got, []string{"/bin/bash", "-o", "pipefail", "-c", "node server.js"}) {
		t.Errorf("shell-form CMD under SHELL = %v", got)
	}
	if got := ParseExec(`["echo", "a, b"]`); !reflect.DeepEqual(got, []string{"echo", "a, b"}) {
		t.Errorf("exec form with a comma = %v", got)
	}
}
