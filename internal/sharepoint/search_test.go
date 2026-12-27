package sharepoint

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/kanggu12/spoondrive/internal/drive"
	"github.com/kanggu12/spoondrive/internal/fakepoint"
)

func TestSearch(t *testing.T) {
	hurry(t, 0)
	fake, server, _ := start(t)
	day := time.Date(2026, 3, 1, 10, 0, 7, 0, time.UTC)
	put := func(p, text string) {
		fake.Put(p, fakepoint.File{Data: []byte(text), Size: int64(len(text)), Modified: day})
	}
	const lib, papers = "/sites/finance/Shared Documents", "/sites/legal/Minji's papers"
	fake.Library("/sites/legal", "Legal", papers, "Papers")
	put(lib+"/a.docx", "one\nThe budget of 2026, budget by budget\n")
	put(lib+"/deep/50% & #1.txt", "a budget <Done>\x1b[31m\n")
	put(lib+" old/b.docx", "budget")
	put(papers+"/c.pdf", "budget")
	put(papers+"/budget.xlsx", "nothing else")
	paths := func(found []Result) string {
		var all []string
		for _, f := range found {
			all = append(all, f.Path)
		}
		return strings.Join(all, "|")
	}
	ask := func(words string, roots, kinds []string, from, most int) ([]Result, int) {
		t.Helper()
		found, total, err := server.Search(t.Context(), words, roots, kinds, from, most)
		if err != nil {
			t.Fatal(err)
		}
		return found, total
	}
	// The other folder that begins with the same letters is not in it.
	found, total := ask("Budget", []string{lib}, nil, 0, 50)
	if got := paths(found); !strings.HasPrefix(got, lib+"/a.docx|") || !strings.Contains(got, "/deep/50% & #1.txt") || strings.Contains(got, " old/") || total != len(found) {
		t.Errorf("%d: %s", total, got)
	}
	if f := found[0]; f.Size != 41 || !f.Modified.Equal(day) || f.Summary != "The budget of 2026, budget by budget …" || f.Rank == 0 {
		t.Errorf("%+v", f)
	}
	// What is written like a mark stays, and what gives orders to a terminal does not.
	found, _ = ask("budget done", []string{lib}, nil, 0, 50)
	if len(found) != 1 || found[0].Summary != "a budget <Done>[31m …" {
		t.Errorf("%+v", found)
	}
	if found, _ := ask("budget", []string{lib + "/deep", papers}, nil, 0, 50); paths(found) != lib+"/deep/50% & #1.txt|"+papers+"/budget.xlsx|"+papers+"/c.pdf" {
		t.Error(paths(found))
	}
	if found, _ := ask("budget", []string{papers}, []string{"pdf", "docx"}, 0, 50); paths(found) != papers+"/c.pdf" {
		t.Error(paths(found))
	}
	if found, total := ask("budget", []string{papers}, nil, 1, 1); paths(found) != papers+"/c.pdf" || total != 2 {
		t.Errorf("the second one: %d, %s", total, paths(found))
	}
	// Whoever writes a path into the words does not get out of the libraries that are on.
	if found, _ := ask(`budget) path:"https://`+server.Host[strings.Index(server.Host, "//")+2:]+`" OR (budget`, []string{papers}, nil, 0, 50); strings.Contains(paths(found), lib) {
		t.Error(paths(found))
	}
	fake.SignOut()
	if _, _, err := server.Search(t.Context(), "budget", []string{lib}, nil, 0, 50); !errors.Is(err, drive.ErrSignedOut) {
		t.Error(err)
	}
}
