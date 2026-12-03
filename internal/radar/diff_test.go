package radar

import "testing"

func kinds(es []Event) []EventKind {
	var out []EventKind
	for _, e := range es {
		out = append(out, e.Kind)
	}
	return out
}

func TestDiffFirstRunIsSilent(t *testing.T) {
	cur := View{Review: []PR{{Repo: "o/a", Number: 1, Since: at(5)}}}
	if es := Diff(nil, at(4), cur); len(es) != 0 {
		t.Fatalf("got %v", kinds(es))
	}
}

func TestDiffReviewRequests(t *testing.T) {
	prevAt := at(10)
	prev := View{Review: []PR{{Repo: "o/a", Number: 1, Since: at(2)}}}
	cur := View{Review: []PR{
		{Repo: "o/a", Number: 1, Since: at(2)},               // unchanged
		{Repo: "o/a", Number: 2, Since: at(11)},              // new
		{Repo: "o/a", Number: 3, Since: at(11), Again: true}, // new, asked again
		{Repo: "o/b", Number: 4, Since: at(1)},               // old request, newly watched repo
	}}
	got := kinds(Diff(&prev, prevAt, cur))
	if len(got) != 2 || got[0] != ReviewRequested || got[1] != AskedAgain {
		t.Fatalf("got %v", got)
	}
}

func TestDiffSearchLag(t *testing.T) {
	prev := View{}
	cur := View{Review: []PR{{Repo: "o/a", Number: 1, Since: at(10).Add(-lag / 2)}}}
	if got := kinds(Diff(&prev, at(10), cur)); len(got) != 1 {
		t.Fatalf("a request made just before the last check should still notify, got %v", got)
	}
}

func TestDiffMyPRs(t *testing.T) {
	prev := View{Mine: []PR{
		{Repo: "o/a", Number: 1, Group: Awaiting, CI: CIPass},
		{Repo: "o/a", Number: 2, Group: Awaiting, CI: CIPending},
		{Repo: "o/a", Number: 3, Group: Approved, CI: CIFail},
	}}
	cur := View{Mine: []PR{
		{Repo: "o/a", Number: 1, Group: Approved, CI: CIPass},
		{Repo: "o/a", Number: 2, Group: Changes, CI: CIFail},
		{Repo: "o/a", Number: 3, Group: Approved, CI: CIFail}, // still failing: no repeat
	}}
	got := kinds(Diff(&prev, at(10), cur))
	want := []EventKind{GotApproved, GotChanges, CIFailing}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}
