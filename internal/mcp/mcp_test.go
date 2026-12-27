package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

type object = map[string]any

// server has a tool of each kind.
func server() *Server {
	return &Server{Name: "test", Version: "1", About: "what this is", Tools: []Tool{
		{Name: "echo", Title: "Echo", Reads: true, Takes: []Param{{Name: "text", Kind: Text, Needs: true, What: "a text"}, {Name: "list", Kind: Texts, What: "a list"},
			{Name: "yes", Kind: Yes, What: "yes or no"}, {Name: "number", Kind: Number, What: "a number"}},
			Do: func(_ context.Context, g Given) (any, []string, error) { return g, []string{"a note"}, nil }},
		{Name: "count", Rows: true, Do: func(context.Context, Given) (any, []string, error) {
			rows := make([]string, 2500)
			for i := range rows {
				rows[i] = fmt.Sprintf("row %d %s", i, strings.Repeat("é&", 10))
			}
			return rows, nil, nil
		}},
		{Name: "long", Do: func(context.Context, Given) (any, []string, error) { return strings.Repeat("é", most), nil, nil }},
		{Name: "deep", Do: func(context.Context, Given) (any, []string, error) {
			return object{"running": true, "libraries": []object{{"name": "a", "files": []string{"x"}}, {"name": "b", "files": strings.Fields(strings.Repeat("abcdefghij ", 9000))}}}, nil, nil
		}},
		{Name: "wide", Do: func(context.Context, Given) (any, []string, error) {
			return strings.Fields(strings.Repeat("abcdefghij ", 9000)), nil, nil
		}},
		{Name: "delete", Destroys: true, Takes: []Param{{Name: "text", Kind: Text}}, Do: func(context.Context, Given) (any, []string, error) { return "all", nil, nil }},
		{Name: "wait", Do: func(ctx context.Context, _ Given) (any, []string, error) { <-ctx.Done(); return nil, nil, ctx.Err() }},
		{Name: "fail", Do: func(context.Context, Given) (any, []string, error) { return nil, nil, errors.New("no luck") }},
		{Name: "break", Do: func(context.Context, Given) (any, []string, error) { panic("oh") }},
	}}
}

// talk writes lines to a server and returns its answers.
func talk(t *testing.T, s *Server, lines ...string) (all []object) {
	t.Helper()
	var out strings.Builder
	if err := s.Serve(t.Context(), strings.NewReader(strings.Join(lines, "\n")), &out); err != nil {
		t.Fatal(err)
	}
	for l := range strings.Lines(out.String()) {
		one := object{}
		if err := json.Unmarshal([]byte(l), &one); err != nil {
			// A batch.
			one = object{"batch": l}
		}
		all = append(all, one)
	}
	return all
}

func call(id any, tool, arguments string) string {
	name, _ := json.Marshal(id)
	return fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"method":"tools/call","params":{"name":%q,"arguments":%s}}`, name, tool, arguments)
}

// said is the text of a result, and whether it is an error.
func said(t *testing.T, answer object) (string, bool) {
	t.Helper()
	result, is := answer["result"].(object)
	if !is {
		t.Fatalf("%v", answer)
	}
	return result["content"].([]any)[0].(object)["text"].(string), result["isError"] == true
}

func TestTheOldWayAndTheNew(t *testing.T) {
	const meta = `"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}`
	for version, want := range map[string]string{"2025-11-25": "2025-11-25", "2024-11-05": "2024-11-05", "1999-01-01": legacy, modern: legacy} {
		got := talk(t, server(), `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"`+version+`"}}`)
		if r := got[0]["result"].(object); r["protocolVersion"] != want || r["instructions"] != "what this is" {
			t.Errorf("%s: %v", version, r)
		}
	}
	got := talk(t, server(), `{"jsonrpc":"2.0","id":1,"method":"server/discover","params":{`+meta+`}}`)
	if r := got[0]["result"].(object); r["resultType"] != "complete" || r["supportedVersions"].([]any)[0] != modern {
		t.Errorf("%v", r)
	}
	got = talk(t, server(), `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"echo","arguments":{"text":"a"},`+meta+`}}`)
	if text, bad := said(t, got[0]); bad || text != `{"text":"a"}` || got[0]["result"].(object)["resultType"] != "complete" {
		t.Errorf("%v", got)
	}
	got = talk(t, server(), strings.Replace(`{"jsonrpc":"2.0","id":3,"method":"tools/list","params":{`+meta+`}}`, modern, "2031-01-01", 1))
	if fault := got[0]["error"].(object); fault["code"] != float64(unknownVersion) {
		t.Errorf("%v", fault)
	}
}

func TestWhatIsNoMessage(t *testing.T) {
	long := `{"jsonrpc":"2.0","id":1,"method":"ping","params":{"x":"` + strings.Repeat("a", longest) + `"}}`
	for text, code := range map[string]float64{`{"jsonrpc":`: notJSON, `{"id":1,"method":"ping"}`: notRequest, `{"jsonrpc":"2.0","id":{},"method":"ping"}`: notRequest, `7`: notRequest,
		`[]`: notRequest, long: notRequest, `{"jsonrpc":"2.0","id":1,"method":"ping","params":[1]}`: wrongParams, `{"jsonrpc":"2.0","id":1,"method":"nothing"}`: noMethod, call(1, "nothing", "{}"): wrongParams} {
		// The one after it is read as if nothing had been.
		got := talk(t, server(), text, "", `{"jsonrpc":"2.0","method":"notifications/initialized"}`, `{"jsonrpc":"2.0","id":"after","method":"ping"}`)
		if len(got) != 2 {
			t.Errorf("%.80s: %v", text, got)
			continue
		}
		// A batch is answered beside the rest, so the two can come the other way round.
		if got[0]["id"] == "after" {
			got[0], got[1] = got[1], got[0]
		}
		if fault, _ := got[0]["error"].(object); fault["code"] != code || got[1]["id"] != "after" {
			t.Errorf("%.80s: %v", text, got)
		}
	}
	got := talk(t, server(), "["+call(1, "echo", `{"text":"a"}`)+`,{"jsonrpc":"2.0","method":"notifications/initialized"},7,`+call(2, "fail", `{}`)+"]")
	if text, _ := got[0]["batch"].(string); strings.Count(text, `"jsonrpc"`) != 3 || strings.Index(text, `"id":1`) > strings.Index(text, `"id":2`) {
		t.Errorf("%v", got)
	}
}

// TestArguments takes what a model means, and refuses all that could mean something else.
func TestArguments(t *testing.T) {
	for given, want := range map[string]string{
		`{"text":"a","list":["b","c"],"yes":true,"number":7}`:  `{"list":["b","c"],"number":7,"text":"a","yes":true}`,
		`{"text":["a"],"list":"b","yes":"false","number":"7"}`: `{"list":["b"],"number":7,"text":"a","yes":false}`,
		`{"text":"","list":null}`:                              `{"text":""}`,
		`{}`:                                                   "echo needs text: a text",
		`null`:                                                 "echo needs text: a text",
		`{"text":null}`:                                        "echo needs text: a text",
		`{"text":"a","words":"b"}`:                             `echo has no parameter "words", only text, list, yes, number`,
		`{"text":7}`:                                           "text has to be a text",
		`{"text":"a","list":[1]}`:                              "list has to be a list of texts",
		`{"text":"a","yes":"perhaps"}`:                         "yes has to be true or false",
		`{"text":"a","number":1.5}`:                            "number has to be a whole number from 0",
		`{"text":"a","number":-1}`:                             "number has to be a whole number from 0",
		`{"text":"a","number":1e300}`:                          "number has to be a whole number from 0",
		`"a"`:                                                  "the arguments of echo are not a JSON object",
	} {
		text, bad := said(t, talk(t, server(), call(1, "echo", given))[0])
		if bad == strings.HasPrefix(want, "{") {
			t.Errorf("%s: %s", given, text)
			continue
		}
		if bad {
			var why struct{ Error, Kind string }
			if json.Unmarshal([]byte(text), &why) != nil || why.Error != want || why.Kind != "usage" {
				t.Errorf("%s: %s, want %s", given, text, want)
			}
		} else if text != want {
			t.Errorf("%s: %s, want %s", given, text, want)
		}
	}
	// Left out it means everything, and nobody may mean that without knowing.
	for given, bad := range map[string]bool{`{}`: false, `{"text":"a"}`: false, `{"text":null}`: true} {
		if text, is := said(t, talk(t, server(), call(1, "delete", given))[0]); is != bad {
			t.Errorf("%s: %s", given, text)
		}
	}
	if text, bad := said(t, talk(t, server(), call(1, "fail", `{"x":1}`))[0]); !bad || !strings.Contains(text, "takes no parameters") {
		t.Errorf("%s", text)
	}
}

// TestLongAnswers reads a long list to its end.
func TestLongAnswers(t *testing.T) {
	seen, from := 0, 0
	for range 100 {
		text, bad := said(t, talk(t, server(), call(1, "count", fmt.Sprintf(`{"offset":%d}`, from)))[0])
		var part struct {
			Total int
			Rows  []string
			Next  *struct{ Offset int }
		}
		if err := json.Unmarshal([]byte(text), &part); err != nil || bad || len(text) > most+200 || part.Total != 2500 {
			t.Fatalf("%v: %d %.200s", err, len(text), text)
		}
		for _, row := range part.Rows {
			if !strings.HasPrefix(row, fmt.Sprintf("row %d ", seen)) {
				t.Fatalf("%q instead of row %d", row, seen)
			}
			seen++
		}
		if part.Next == nil {
			break
		}
		from = part.Next.Offset
	}
	if seen != 2500 {
		t.Errorf("%d rows", seen)
	}
	if text, _ := said(t, talk(t, server(), call(1, "count", `{"offset":9999}`))[0]); text != `{"total":2500,"rows":[]}` {
		t.Errorf("%.200s", text)
	}
	if text, _ := said(t, talk(t, server(), call(1, "deep", "{}"))[0]); len(text) > most || !json.Valid([]byte(text)) ||
		!strings.Contains(text, `"running":true`) || !strings.Contains(text, `"files_left_out":`) || strings.Contains(text, "libraries_left_out") {
		t.Errorf("%d bytes: %.300s", len(text), text)
	}
	if text, _ := said(t, talk(t, server(), call(1, "wide", "{}"))[0]); len(text) > most || !json.Valid([]byte(text)) || !strings.Contains(text, `"rows_left_out":`) {
		t.Errorf("%d bytes: %.300s", len(text), text)
	}
	if text, _ := said(t, talk(t, server(), call(1, "long", "{}"))[0]); len(text) > most+100 || strings.ContainsRune(text, '\uFFFD') || !strings.HasSuffix(text, "bytes more") {
		t.Errorf("%d bytes, and at the end %q", len(text), text[len(text)-40:])
	}
}

func TestAToolThatBreaks(t *testing.T) {
	s, told := server(), ""
	s.Broke = func(tool string, why any) { told = fmt.Sprint(tool, why) }
	got := talk(t, s, call(1, "break", "{}"))
	if text, bad := said(t, got[0]); !bad || !strings.Contains(text, "oh") || told != "breakoh" {
		t.Errorf("%s, %q", text, told)
	}
}

// TestLongCalls has calls that wait, and others beside them.
func TestLongCalls(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		in, to := io.Pipe()
		from, out := io.Pipe()
		ended := make(chan error, 1)
		go func() { ended <- server().Serve(t.Context(), in, out); out.Close() }()
		lines := bufio.NewScanner(from)
		say := func(text string) { io.WriteString(to, text+"\n") }
		say(call("long", "wait", "{}"))
		say(call("short", "echo", `{"text":"a"}`))
		if lines.Scan(); !strings.Contains(lines.Text(), `"short"`) {
			t.Errorf("%s", lines.Text())
		}
		// One that is given up gets no answer.
		say(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":"long"}}`)
		say(call("other", "wait", "{}"))
		start := time.Now()
		to.Close()
		if lines.Scan(); !strings.Contains(lines.Text(), `"other"`) || time.Since(start) != goodbye {
			t.Errorf("after %v: %s", time.Since(start), lines.Text())
		}
		if lines.Scan() {
			t.Errorf("%s", lines.Text())
		}
		if err := <-ended; err != nil {
			t.Error(err)
		}
	})
}

// TestNobodyListens ends when the client is gone.
func TestNobodyListens(t *testing.T) {
	in, to := io.Pipe()
	defer to.Close()
	ended := make(chan error, 1)
	go func() { ended <- server().Serve(t.Context(), in, broken{}) }()
	fmt.Fprintln(to, `{"jsonrpc":"2.0","id":1,"method":"ping"}`)
	select {
	case err := <-ended:
		if err == nil {
			t.Error("no error")
		}
	case <-time.After(10 * time.Second):
		t.Error("it goes on")
	}
}

type broken struct{}

func (broken) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

// TestCanceledInTheQueue gives up a call that waits for its turn. It must not begin because of that.
func TestCanceledInTheQueue(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		free, ran := make(chan struct{}), false
		s := &Server{Name: "test", Tools: []Tool{
			{Name: "slow", Do: func(context.Context, Given) (any, []string, error) { <-free; return "ok", nil, nil }},
			{Name: "delete", Do: func(context.Context, Given) (any, []string, error) { ran = true; return "gone", nil, nil }}}}
		in, to := io.Pipe()
		ended := make(chan error, 1)
		go func() { ended <- s.Serve(t.Context(), in, io.Discard) }()
		for i := range atOnce {
			fmt.Fprintln(to, call(i, "slow", "{}"))
		}
		synctest.Wait()
		fmt.Fprintln(to, call("late", "delete", "{}"))
		synctest.Wait()
		fmt.Fprintln(to, `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":"late"}}`)
		synctest.Wait()
		close(free)
		to.Close()
		if err := <-ended; err != nil || ran {
			t.Errorf("%v, and it ran: %v", err, ran)
		}
	})
}

// TestAToolThatDoesNotStop does not keep the program from ending.
func TestAToolThatDoesNotStop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		free := make(chan struct{})
		s := &Server{Name: "test", Tools: []Tool{{Name: "deaf", Do: func(context.Context, Given) (any, []string, error) { <-free; return nil, nil, nil }}}}
		start := time.Now()
		if err := s.Serve(t.Context(), strings.NewReader(call(1, "deaf", "{}")), io.Discard); err != nil || time.Since(start) != 2*goodbye {
			t.Errorf("%v after %v", err, time.Since(start))
		}
		close(free)
	})
}
