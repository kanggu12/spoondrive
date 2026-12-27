package text

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

func TestPassages(t *testing.T) {
	var b strings.Builder
	for i := range 2000 {
		switch i {
		case 700:
			b.WriteString("The budget for the new building is 4 million.\n")
		case 1500:
			b.WriteString("회의에서는 예산안을 다시 검토하기로 했다.\n")
		default:
			fmt.Fprintf(&b, "Line %d is about the building and other things of every day.\n", i)
		}
	}
	text := b.String()
	for words, want := range map[string]string{"building budget": "4 million", "예산": "예산안을", "BUDGET?": "4 million"} {
		found := Passages(text, words, 1500)
		if len(found) != 1 || !strings.Contains(found[0].Text, want) || text[found[0].Offset:][:len(found[0].Text)] != found[0].Text {
			t.Errorf("%s: %+v", words, found)
		}
	}
	// Words of one letter, and those of a Mac, which writes a letter in parts.
	for text, words := range map[string]string{"그 돈은 어디에 있나": "돈", norm.NFD.String("예산을 다시 봅니다"): "예산", "예산을 다시 봅니다": norm.NFD.String("예산"), "a café": norm.NFD.String("café")} {
		if found := Passages(text, words, 1500); len(found) != 1 || found[0].Text != text {
			t.Errorf("%q in %q: %v", words, text, found)
		}
	}
	if found := Passages(text, "budget", 300); len(found) != 1 || len(found[0].Text) > 300 || !strings.Contains(found[0].Text, "budget") {
		t.Errorf("a short one: %+v", found)
	}
	if found := Passages(text, "elephant", 1500); found != nil {
		t.Errorf("%v", found)
	}
	if found := Passages(text, " ?!", 1500); found != nil {
		t.Errorf("%v", found)
	}
	// Words that are in every line bring nothing by themselves.
	if found := Passages(text, "budget 예산 building and other things", 6000); len(found) != 2 || !strings.Contains(found[0].Text, "4 million") || !strings.Contains(found[1].Text, "예산안을") {
		t.Errorf("%d passages: %+v", len(found), found)
	}
	// One place that repeats the question does not push out the one with the answer.
	everyday := strings.Repeat("the weather and the people of the town were fine that day, 날씨가 좋았고 사람들이 모였다.\n", 200)
	for _, c := range [][3]string{
		{"개인정보보호위원회 예산", "개인정보보호위원회 개인정보보호위원회는 신고를 받는다.\n", "올해 예산은 4억 원이다.\n"},
		{"출장비 정산 기한은 언제까지인가요", "자주 묻는 질문: 출장비 정산 기한은 언제까지인가요? 다음 쪽을 보세요.\n", "정산은 다음 달 5일까지 한다.\n"},
		{"travel cost approval limit for foreign business trips", "Contents: travel cost approval limit for foreign business trips ..... page 12\n", "A limit of 300 euros a night applies abroad.\n"},
		{"travel budget", "travel travel travel\n", "The budget is 4 million.\n"},
	} {
		found := Passages(everyday+c[1]+everyday+c[2]+everyday, c[0], 8000)
		if !slices.ContainsFunc(found, func(p Passage) bool { return strings.Contains(p.Text, c[2]) }) {
			t.Errorf("%s: the answer is not among %d passages", c[0], len(found))
		}
	}
	// In the order of the text, and what follows each other in one piece.
	found := Passages(text, "building", 6000)
	size := 0
	for i, p := range found {
		size += len(p.Text)
		if i > 0 && p.Offset <= found[i-1].Offset+len(found[i-1].Text) {
			t.Errorf("%d follows %d", p.Offset, found[i-1].Offset)
		}
	}
	if size > 6000 || size < 3000 {
		t.Errorf("%d bytes", size)
	}
}

func TestBreak(t *testing.T) {
	for _, text := range []string{"가나다라마바사 아자차카\n타파하", strings.Repeat("x", 50), "a b c d e f g h i", "\n\n\n\n\n"} {
		for most := 1; most < 20; most++ {
			again := ""
			for from := 0; from < len(text); {
				to := Break(text, from, most)
				if to <= from || !utf8.ValidString(text[from:to]) || to-from > max(most, 3) {
					t.Fatalf("%q by %d: from %d to %d", text, most, from, to)
				}
				again += text[from:to]
				from = to
			}
			if again != text {
				t.Errorf("%q", again)
			}
		}
	}
	if at := Break("one line\nand another", 0, 14); at != 9 {
		t.Errorf("it breaks at %d", at)
	}
}

func TestTerms(t *testing.T) {
	var all []string
	Terms("GPU서버 2대, Q3-plan 값", func(s string) { all = append(all, s) })
	if want := []string{"gpu", "서버", "2", "대", "q3", "plan", "값"}; !slices.Equal(all, want) {
		t.Errorf("%q", all)
	}
}

func BenchmarkPassages(b *testing.B) {
	text := strings.Repeat("회의에서는 예산안을 다시 검토하기로 했다. The budget for the building.\n", 8<<20/90)
	for b.Loop() {
		Passages(text, "예산 building", 6000)
	}
}
