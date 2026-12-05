// Tests for the reading of readers (private asks, the owner's answers of
// 2026-12-03, as the coordinator relayed them).
//
// A Type version with the key opens "Who sees it" with one sentence:
//
//	Only {who} see it, where they can see its container; an agent sees it
//	only when it acts for the requester.                  (part readers)
//
// citing readers; {who} is the requester (creator), whoever a field names
// (field:<id>) and anyone with a role (role:<name>). Without creator, the
// last clause reads "no agent sees it". A Type without the key has no
// such sentence: its scope alone decides, as before.
package reading_test

import (
	"slices"
	"testing"

	"github.com/francoisnyc/work-kernel/internal/contracts"
	"github.com/francoisnyc/work-kernel/internal/reading"
	"github.com/francoisnyc/work-kernel/internal/typedef"
)

func readersReading(t *testing.T, rest string) *reading.Reading {
	t.Helper()
	src := "id: memo\nversion: 1\nfields:\n  - {id: f_to, type: principal}\n  - {id: f_cc, type: principal, multiple: true, max: 3}\n" + rest
	ty, err := typedef.Parse([]byte(src))
	if err != nil {
		t.Fatalf("parse: %v\n%s", err, src)
	}
	return reading.Read(ty, contracts.Default())
}

func TestReading_Readers(t *testing.T) {
	cases := []struct {
		name, key, text string
		parts           []reading.Part
	}{
		{"a question", "readers: [creator, 'field:f_to']\n",
			"Only the requester and whoever `f_to` names see it, where they can see its container; an agent sees it only when it acts for the requester.",
			[]reading.Part{reading.Readers, reading.WhoCreator, reading.WhoField}},
		{"an approval", "readers: [creator, 'role:approver']\n",
			"Only the requester and anyone with the role approver see it, where they can see its container; an agent sees it only when it acts for the requester.",
			[]reading.Part{reading.Readers, reading.WhoCreator, reading.WhoRole}},
		{"all three", "readers: [creator, 'field:f_to', 'role:keeper']\n",
			"Only the requester, whoever `f_to` names and anyone with the role keeper see it, where they can see its container; an agent sees it only when it acts for the requester.",
			[]reading.Part{reading.Readers, reading.WhoCreator, reading.WhoField, reading.WhoRole}},
		{"the creator alone", "readers: [creator]\n",
			"Only the requester sees it, where they can see its container; an agent sees it only when it acts for the requester.",
			[]reading.Part{reading.Readers, reading.WhoCreator}},
		{"without creator", "readers: ['field:f_cc', 'role:auditor']\n",
			"Only whoever `f_cc` names and anyone with the role auditor see it, where they can see its container; no agent sees it.",
			[]reading.Part{reading.Readers, reading.WhoField, reading.WhoRole}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := sentencesOf(readersReading(t, c.key), "Who sees it")
			if len(got) == 0 {
				t.Fatalf("no section Who sees it")
			}
			// It opens the section.
			s := got[0]
			if s.Text != c.text {
				t.Errorf("the first sentence of Who sees it =\n  %s\nwant\n  %s", s.Text, c.text)
			}
			if !slices.Equal(s.Parts, c.parts) {
				t.Errorf("parts %v, want %v", s.Parts, c.parts)
			}
			if !slices.Equal(s.Paths, []string{"readers"}) {
				t.Errorf("paths %v, want [readers]", s.Paths)
			}
		})
	}
}

func TestReading_Readers_AbsentReadsAsBefore(t *testing.T) {
	for _, sec := range readersReading(t, "").Sections {
		for _, s := range sec.Sentences {
			if slices.Contains(s.Parts, reading.Readers) {
				t.Errorf("a Type without the key reads: %s", s.Text)
			}
		}
	}
}

// The repository's question@4 and action_approval@4 say who sees them.
func TestReading_Readers_TheAskTypes(t *testing.T) {
	types, err := typedef.ParseDir("../../types")
	if err != nil {
		t.Fatalf("ParseDir: %v", err)
	}
	want := map[string]string{
		"question@4":        "Only the requester and whoever `f_to` names see it, where they can see its container; an agent sees it only when it acts for the requester.",
		"action_approval@4": "Only the requester and anyone with the role approver see it, where they can see its container; an agent sees it only when it acts for the requester.",
		"question@5":        "Only the requester and whoever `f_to` names see it, where they can see its container; an agent sees it only when it acts for the requester.",
		"action_approval@5": "Only the requester and anyone with the role approver see it, where they can see its container; an agent sees it only when it acts for the requester.",
		"action_approval@6": "Only the requester, anyone with the role approver and whoever `f_decided_by` names see it, where they can see its container; an agent sees it only when it acts for the requester.",
	}
	seen := 0
	for _, ty := range types {
		r := reading.Read(ty, contracts.Default())
		text, private := want[r.Type]
		var got []string
		for _, s := range sentencesOf(r, "Who sees it") {
			if slices.Contains(s.Parts, reading.Readers) {
				got = append(got, s.Text)
			}
		}
		switch {
		case private:
			seen++
			if len(got) != 1 || got[0] != text {
				t.Errorf("%s reads %q, want %q", r.Type, got, text)
			}
		case len(got) > 0:
			t.Errorf("%s has no readers and reads: %q", r.Type, got)
		}
	}
	if seen != len(want) {
		t.Errorf("read %d of the %d ask Types", seen, len(want))
	}
}

// Who sees an Item whose Type declares readers: its requester, the person
// a field names and the holders of a role; nobody else, and no agent but
// one acting for the requester.
var _ = addWitness(witness{
	name:  "readers",
	parts: []reading.Part{reading.Readers},
	sentences: map[string][]string{
		"w_secret@1": {"Only the requester, whoever `f_to` names and anyone with the role keeper see it, where they can see its container; an agent sees it only when it acts for the requester."},
	},
	story: `
story: witness - who sees an Item whose Type declares readers
author: written by Claude as a witness of the reading of readers
day1: 2026-12-07
observer: alice
people:
  alice: {}
  bob: {}
  carol: {}
  kay: {roles: [keeper]}
  bot: {agent: true, roles: [keeper]}
steps:
  - day 1 09:00 alice creates s1 as w_secret@1 with f_to = bob
  - 'day 1 09:01 alice sees s1 with f_to = bob'
  - 'day 1 09:02 bob sees s1 with f_to = bob'
  - 'day 1 09:03 kay sees s1 with f_to = bob'
  - day 1 09:04 carol cannot see s1
  - 'day 1 09:05 bot for alice sees s1 with f_to = bob'
  - day 1 09:06 bot for bob cannot see s1
  - day 1 09:07 bot for carol cannot see s1
  - day 1 09:08 bot cannot see s1
  - day 1 09:09 alice updates s1 with f_to = carol
  - 'day 1 09:10 carol sees s1 with f_to = carol'
  - day 1 09:11 bob cannot see s1
until: day 2 00:00
expect:
  - "day 1 09:00 s1: alice created it in open"
  - "day 1 09:09 s1: alice updated it"
`,
})
