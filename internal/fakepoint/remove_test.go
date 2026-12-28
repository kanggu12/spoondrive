package fakepoint

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	web  = "/sites/finance"
	docs = web + "/Shared Documents"
)

// caller asks a fake over the network, as the program does.
type caller struct {
	t     *testing.T
	at    string
	fake  *Server
	token string
	in    string
}

// started runs a fake with a folder Work, and signs in to it.
func started(t *testing.T) *caller {
	t.Helper()
	fake := New()
	fake.Library(web, "Finance", docs, "Documents")
	fake.Put(docs+"/Work/Plan.txt", File{Data: []byte("first"), Modified: time.Now().Add(-time.Hour)})
	fake.Put(docs+"/Work/Plan.txt", File{Data: []byte("second"), Modified: time.Now().Add(-time.Minute)})
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	c := &caller{t: t, at: server.URL, fake: fake, in: fake.SignIn()}
	var is struct{ FormDigestValue string }
	if status, body := c.send("POST", web+"/_api/contextinfo", ""); status != http.StatusOK || json.Unmarshal(body, &is) != nil {
		t.Fatalf("no token: %d %s", status, body)
	}
	c.token = is.FormDigestValue
	return c
}

// send sends one request, and returns 0 when no answer comes.
func (c *caller) send(method, address, body string) (int, []byte) {
	c.t.Helper()
	r, err := http.NewRequest(method, c.at+address, strings.NewReader(body))
	if err != nil {
		c.t.Fatal(err)
	}
	r.AddCookie(&http.Cookie{Name: "FedAuth", Value: c.in})
	r.Header.Set("X-RequestDigest", c.token)
	r.Header.Set("Depth", "1")
	// A connection of its own, or the client sends it again when an old one breaks.
	r.Close = true
	got, err := http.DefaultClient.Do(r)
	if err != nil {
		return 0, nil
	}
	defer got.Body.Close()
	data, _ := io.ReadAll(got.Body)
	return got.StatusCode, data
}

// lit is a path as a parameter in an address.
func lit(p string) string { return "'" + url.PathEscape(strings.ReplaceAll(p, "'", "''")) + "'" }

func about(kind, p string) string {
	return web + "/_api/web/Get" + kind + "ByServerRelativePath(decodedurl=" + lit(docs+"/"+p) + ")"
}

func (c *caller) recycle(p, tag string) (int, []byte) {
	c.t.Helper()
	return c.send("POST", about("File", p)+"/RecycleWithParameters", fmt.Sprintf(`{"parameters":{"ETagMatch":%q,"BypassSharedLock":false}}`, tag))
}

func (c *caller) recycleFolder(p string) (int, []byte) {
	c.t.Helper()
	return c.send("POST", about("Folder", p)+"/RecycleWithParameters", `{"parameters":{"DeleteIfEmpty":true,"BypassSharedLock":false}}`)
}

func (c *caller) moveFile(from, to string) (int, []byte) {
	c.t.Helper()
	return c.send("POST", about("File", from)+"/MoveToUsingPath(DecodedUrl="+lit(docs+"/"+to)+",moveOperations=0)", "")
}

func (c *caller) moveFolder(from, to string) (int, []byte) {
	c.t.Helper()
	return c.send("POST", about("Folder", from)+"/MoveToUsingPath(DecodedUrl="+lit(docs+"/"+to)+")", "")
}

// info is what the REST interface says about a file or a folder.
type info struct {
	Exists                       bool
	Name, ETag, UniqueID, Length string
	ItemCount                    int
	TimeLastModified             time.Time
}

func (c *caller) info(kind, p string) (is info) {
	c.t.Helper()
	status, body := c.send("GET", about(kind, p), "")
	if status == http.StatusNotFound {
		return is
	}
	if status != http.StatusOK || json.Unmarshal(body, &is) != nil {
		c.t.Fatalf("%s %s: %d %s", kind, p, status, body)
	}
	return is
}

// names are what is below a folder, as the network shows it.
func (c *caller) names(p string) (all []string) {
	c.t.Helper()
	status, body := c.send("PROPFIND", (&url.URL{Path: docs + "/" + p}).EscapedPath(), "")
	if status == http.StatusNotFound {
		return nil
	}
	for part := range strings.SplitSeq(string(body), "<D:href>") {
		at, _, is := strings.Cut(part, "</D:href>")
		if name := at[strings.LastIndexByte(at, '/')+1:]; is && !strings.HasSuffix(at, halfEscaped(docs+"/"+p)) {
			all = append(all, name)
		}
	}
	slices.Sort(all)
	return all
}

// is compares the status and the number of the error of an answer.
func (c *caller) is(what string, status int, body []byte, want int, code string) {
	c.t.Helper()
	if status != want || !strings.Contains(string(body), `"code":"`+code) && code != "" {
		c.t.Errorf("%s: %d %s, want %d %s", what, status, body, want, code)
	}
}

// same fails unless nothing has changed since a look.
func (c *caller) same(what string, before []string) {
	c.t.Helper()
	if now := c.all(); !slices.Equal(now, before) {
		c.t.Errorf("%s changed something:\n%q\nit was\n%q", what, now, before)
	}
}

// all is all that there is, with the versions and what is in them.
func (c *caller) all() (all []string) {
	for _, p := range c.fake.Names(docs) {
		data, _ := c.fake.Has(p)
		all = append(all, fmt.Sprintf("%s %s %q %q", p, c.fake.ID(strings.TrimSuffix(p, "/")), data, c.fake.Versions(p)))
	}
	return all
}

func TestTheBin(t *testing.T) {
	c := started(t)
	plan := docs + "/Work/Plan.txt"
	id, was := c.fake.ID(plan), c.info("File", "Work/Plan.txt")
	if was.UniqueID != id || !strings.EqualFold(was.ETag, `"{`+id+`},2"`) || was.Name != "Plan.txt" || was.Length != "6" {
		t.Errorf("the server says %+v of the file %s", was, id)
	}
	status, body := c.recycle("Work/Plan.txt", was.ETag)
	c.is("the version that is there", status, body, http.StatusOK, "")
	var got struct{ Value string }
	_ = json.Unmarshal(body, &got)
	bin := c.fake.Bin()
	if len(bin) != 1 || !reflect.DeepEqual(bin[0], Binned{ID: got.Value, Path: plan, ETag: was.ETag, Data: []byte("second")}) {
		t.Fatalf("in the bin: %+v, and the answer was %s", bin, body)
	}
	if _, there := c.fake.Has(plan); there || c.fake.ID(plan) != "" || c.info("File", "Work/Plan.txt").Exists {
		t.Error("the file is still there")
	}
	if !c.info("Folder", "Work").Exists {
		t.Error("the folder went with its last file")
	}
	status, body = c.recycle("Work/Plan.txt", was.ETag)
	c.is("once more", status, body, http.StatusNotFound, "-2130575338")

	restore := web + "/_api/web/RecycleBin('" + got.Value + "')/restore()"
	status, body = c.send("POST", restore, "")
	c.is("restore", status, body, http.StatusOK, "")
	data, _ := c.fake.Has(plan)
	next := was
	next.ETag = strings.Replace(was.ETag, ",2", ",3", 1)
	if back := c.info("File", "Work/Plan.txt"); c.fake.ID(plan) != id || back != next || string(data) != "second" {
		t.Errorf("back came %+v with %q, and it was %+v", back, data, was)
	}
	if v := c.fake.Versions(plan); len(v) != 1 || string(v[0]) != "first" {
		t.Errorf("the versions before it: %q", v)
	}
	if len(c.fake.Bin()) != 0 {
		t.Error("it is still in the bin")
	}
	status, body = c.send("POST", restore, "")
	c.is("restore it again", status, body, http.StatusNotFound, "-2147024893")

	// Somebody else has the name meanwhile, and then the folder is gone too.
	c.recycle("Work/Plan.txt", next.ETag)
	c.fake.Put(plan, File{Data: []byte("of somebody else")})
	if !c.fake.Restore(c.fake.Bin()[0].ID) || c.fake.Restore("no such number") {
		t.Error("restoring works for what is in the bin, and for nothing else")
	}
	if names := c.names("Work"); !slices.Equal(names, []string{"Plan.txt", "Plan1.txt"}) || c.fake.ID(docs+"/Work/Plan1.txt") != id {
		t.Errorf("in the folder: %q", names)
	}
	for _, name := range []string{"Plan.txt", "Plan1.txt"} {
		c.recycle("Work/"+name, c.info("File", "Work/"+name).ETag)
	}
	status, body = c.recycleFolder("Work")
	c.is("the empty folder", status, body, http.StatusOK, "")
	if bin := c.fake.Bin(); len(bin) != 3 || !bin[2].Folder || bin[2].Path != docs+"/Work" || c.names("Work") != nil {
		t.Errorf("in the bin: %+v", bin)
	}
	c.fake.Restore(c.fake.Bin()[1].ID)
	if names := c.names("Work"); !slices.Equal(names, []string{"Plan1.txt"}) {
		t.Errorf("a file whose folder was gone came back into %q", names)
	}
}

func TestOnlyTheVersionThatIsMeant(t *testing.T) {
	c := started(t)
	c.fake.Put(docs+"/Work/Other.txt", File{Data: []byte("other")})
	now := c.info("File", "Work/Plan.txt").ETag
	before := c.all()
	for what, tag := range map[string]string{
		"an older version":           strings.Replace(now, ",2", ",1", 1),
		"another file":               c.info("File", "Work/Other.txt").ETag,
		"a file that is not there":   `"{00000000-0000-4000-8000-000000000000},1"`,
		"a tag without its quotes":   strings.Trim(now, `"`),
		"the number of a file alone": now[:strings.IndexByte(now, ',')] + `"`,
	} {
		status, body := c.recycle("Work/Plan.txt", tag)
		c.is(what, status, body, http.StatusConflict, "-2130246326")
	}
	c.same("a wrong version", before)
	if n := len(c.fake.Strange()); n != 0 {
		t.Errorf("%d requests were strange: %q", n, c.fake.Strange())
	}

	// A new tag for the same contents is another version too.
	was := c.info("File", "Work/Plan.txt")
	c.fake.Retag(docs + "/Work/Plan.txt")
	if is := c.info("File", "Work/Plan.txt"); is.ETag == was.ETag || is.UniqueID != was.UniqueID || !is.TimeLastModified.Equal(was.TimeLastModified) || len(c.fake.Versions(docs+"/Work/Plan.txt")) != 1 {
		t.Errorf("a new tag made %+v out of %+v", is, was)
	}
	status, body := c.recycle("Work/Plan.txt", was.ETag)
	c.is("the tag before", status, body, http.StatusConflict, "-2130246326")

	// Nothing may ask for these.
	before = c.all()
	file, folder := about("File", "Work/Plan.txt"), about("Folder", "Work")
	strange := []struct{ method, address, body string }{
		{"POST", file + "/RecycleWithParameters", `{"parameters":{"BypassSharedLock":false}}`},
		{"POST", file + "/RecycleWithParameters", `{"parameters":{"ETagMatch":"*"}}`},
		{"POST", file + "/RecycleWithParameters", fmt.Sprintf(`{"parameters":{"ETagMatch":%q,"BypassSharedLock":true}}`, now)},
		{"POST", file + "/RecycleWithParameters", ``},
		{"POST", folder + "/RecycleWithParameters", `{"parameters":{"DeleteIfEmpty":false}}`},
		{"POST", folder + "/RecycleWithParameters", `{"parameters":{"DeleteIfEmpty":true,"BypassSharedLock":true}}`},
		{"POST", file + "/MoveToUsingPath(DecodedUrl=" + lit(docs+"/x.txt") + ",moveOperations=1)", ""},
		{"POST", file + "/MoveToUsingPath(DecodedUrl=" + lit(docs+"/x.txt") + ")", ""},
		{"POST", file + "/DeleteObject", ""},
		{"POST", file + "/Recycle()", ""},
		{"POST", folder + "/Recycle()", ""},
		{"DELETE", (&url.URL{Path: docs + "/Work/Plan.txt"}).EscapedPath(), ""},
		{"MOVE", (&url.URL{Path: docs + "/Work/Plan.txt"}).EscapedPath(), ""},
	}
	for _, r := range strange {
		if status, _ := c.send(r.method, r.address, r.body); status < 400 {
			t.Errorf("%s %s %s: %d", r.method, r.address, r.body, status)
		}
	}
	c.same("something strange", before)
	if all := c.fake.Strange(); len(all) != len(strange) || all[0] != "POST "+web+"/_api/web/GetFileByServerRelativePath(decodedurl='"+docs+"/Work/Plan.txt')/RecycleWithParameters" {
		t.Errorf("%d of %d were strange: %q", len(all), len(strange), all)
	}
	if len(c.fake.Bin()) != 0 {
		t.Error("something is in the bin")
	}

	// Without a token nobody changes anything.
	c.token = "0x00"
	status, body = c.recycle("Work/Plan.txt", c.info("File", "Work/Plan.txt").ETag)
	c.is("no token", status, body, http.StatusForbidden, "-2130575251")
	c.same("a request without a token", before)
	if c.send("POST", file+"/DeleteObject", ""); len(c.fake.Strange()) != len(strange)+1 {
		t.Error("a strange request without a token was not noted")
	}
}

func TestOnlyAnEmptyFolder(t *testing.T) {
	c := started(t)
	c.fake.Folder(docs + "/Work/Empty")
	if is := c.info("Folder", "Work"); is.ItemCount != 2 || is.Name != "Work" || is.UniqueID != c.fake.ID(docs+"/Work") || is.UniqueID == "" {
		t.Errorf("the server says %+v of the folder", is)
	}
	if c.info("Folder", "Nowhere").Exists || c.info("Folder", "Work/Plan.txt").Exists {
		t.Error("there is a folder that nobody made")
	}
	before := c.all()
	status, body := c.recycleFolder("Work")
	c.is("a folder with a file", status, body, http.StatusInternalServerError, "-2130575223")
	c.same("a folder that is not empty", before)
	status, body = c.recycleFolder("Nowhere")
	c.is("no folder", status, body, http.StatusNotFound, "-2130575338")

	// This person sees nothing in it.
	hidden := docs + "/Work/Empty/Salaries.txt"
	c.fake.Put(hidden, File{Data: []byte("hidden")})
	c.fake.Hide(hidden, true)
	if names := c.names("Work/Empty"); len(names) != 0 || c.info("File", "Work/Empty/Salaries.txt").Exists {
		t.Errorf("somebody sees %q", names)
	}
	if status, _ := c.send("GET", (&url.URL{Path: hidden}).EscapedPath(), ""); status != http.StatusNotFound {
		t.Errorf("reading what is hidden: %d", status)
	}
	if _, body = c.send("GET", web+"/_api/web/GetList(@l)/items?@l="+lit(docs)+"&$select=FileRef&$top=100", ""); strings.Contains(string(body), "Salaries") || !strings.Contains(string(body), "Plan.txt") {
		t.Errorf("the list of all items: %s", body)
	}
	if n := c.info("Folder", "Work/Empty").ItemCount; n != 1 {
		t.Errorf("%d items in a folder with a hidden file", n)
	}
	status, body = c.recycleFolder("Work/Empty")
	c.is("a folder with a hidden file", status, body, http.StatusInternalServerError, "-2130575223")
	if _, there := c.fake.Has(hidden); !there {
		t.Fatal("the hidden file is gone")
	}
	c.fake.Break(Faults{Blind: true})
	status, body = c.recycleFolder("Work/Empty")
	c.is("a server that does not see it either", status, body, http.StatusOK, "")
	if _, there := c.fake.Has(hidden); there {
		t.Error("the hidden file is still there")
	}
	// It comes back with the folder, and is hidden as before.
	c.fake.Restore(c.fake.Bin()[0].ID)
	if data, _ := c.fake.Has(hidden); string(data) != "hidden" || len(c.names("Work/Empty")) != 0 {
		t.Errorf("back came %q, and somebody sees %q", data, c.names("Work/Empty"))
	}
}

func TestMovesKeepWhatAFileIs(t *testing.T) {
	c := started(t)
	c.fake.Put(docs+"/Work/Deep/Large.bin", File{Size: 5000})
	c.fake.Put(docs+"/Work/PLANS.txt", File{Data: []byte("taken")})
	c.fake.Folder(docs + "/Archive")
	was, id := c.info("File", "Work/Plan.txt"), c.fake.ID(docs+"/Work/Plan.txt")

	before := c.all()
	for _, to := range []string{"Work/PLANS.txt", "Work/plans.TXT", "Work/deep", "archive"} {
		status, body := c.moveFile("Work/Plan.txt", to)
		c.is("a file to "+to, status, body, http.StatusBadRequest, "-2130575257")
		status, body = c.moveFolder("Archive", to)
		if to != "archive" {
			c.is("a folder to "+to, status, body, http.StatusBadRequest, "-2130575257")
		}
	}
	// Only the case of its letters: that is done, and here it goes back at once.
	if !slices.Contains(c.names(""), "archive") {
		t.Errorf("a folder whose letters should be others: %q", c.names(""))
	}
	c.moveFolder("archive", "Archive")
	status, body := c.moveFile("Work/Nothing.txt", "x.txt")
	c.is("a file that is not there", status, body, http.StatusNotFound, "-2130575338")
	status, body = c.moveFile("Work/Plan.txt", "Nowhere/Plan.txt")
	c.is("into a folder that is not there", status, body, http.StatusInternalServerError, "-2130247142")
	if status, _ := c.moveFolder("Work", "Work/Deep/Work"); status < 400 {
		t.Errorf("a folder into itself: %d", status)
	}
	c.same("a move that cannot be", before)

	// Another folder makes another version of it, and that is not in its history.
	was.ETag = strings.Replace(was.ETag, ",2", ",3", 1)
	for _, to := range []string{"Archive/May.txt", "Archive/MAY.txt"} {
		from := "Work/Plan.txt"
		if to == "Archive/MAY.txt" {
			from = "Archive/May.txt"
		}
		status, body := c.moveFile(from, to)
		c.is(from+" to "+to, status, body, http.StatusOK, "")
		is, want := c.info("File", to), was
		want.Name, want.TimeLastModified = to[strings.IndexByte(to, '/')+1:], is.TimeLastModified
		if is != want || c.fake.ID(docs+"/"+to) != id || c.fake.ID(docs+"/"+from) != "" || len(c.fake.Versions(docs+"/"+to)) != 1 {
			t.Errorf("%s to %s made %+v out of %+v", from, to, is, was)
		}
	}

	// A folder goes with all that is in it, and everything keeps its number and its contents.
	folder, large, made := c.fake.ID(docs+"/Work"), c.fake.ID(docs+"/Work/Deep/Large.bin"), c.fake.Bytes(docs+"/Work/Deep/Large.bin", 0, 5000)
	status, body = c.moveFolder("Work", "Archive/2026")
	c.is("a folder", status, body, http.StatusOK, "")
	if c.names("Work") != nil || !slices.Equal(c.names("Archive/2026"), []string{"Deep", "PLANS.txt"}) {
		t.Errorf("there are %q and %q", c.names("Work"), c.names("Archive/2026"))
	}
	if c.fake.ID(docs+"/Archive/2026") != folder || c.fake.ID(docs+"/Archive/2026/Deep/Large.bin") != large ||
		!bytes.Equal(c.fake.Bytes(docs+"/Archive/2026/Deep/Large.bin", 0, 5000), made) {
		t.Error("what was in the folder is something else now")
	}
	// The same by somebody else, who cannot do more than that either.
	if !c.fake.Move(docs+"/Archive/2026", docs+"/Work") || c.fake.Move(docs+"/Work", docs+"/archive") || c.fake.Move(docs+"/Nothing", docs+"/x") {
		t.Error("a colleague can do something else than this person")
	}
	if c.fake.ID(docs+"/Work/Deep/Large.bin") != large || c.names("Archive/2026") != nil {
		t.Error("a colleague cannot move a folder")
	}
}

func TestLockedFilesStay(t *testing.T) {
	c := started(t)
	c.fake.Lock(docs+"/Work/Plan.txt", true)
	before := c.all()
	status, body := c.recycle("Work/Plan.txt", c.info("File", "Work/Plan.txt").ETag)
	c.is("delete", status, body, http.StatusLocked, "-2147018887")
	status, body = c.moveFile("Work/Plan.txt", "Work/May.txt")
	c.is("move", status, body, http.StatusLocked, "-2147018887")
	status, body = c.moveFolder("Work", "Works")
	c.is("move its folder", status, body, http.StatusLocked, "-2147018887")
	c.same("a locked file", before)
	c.fake.Lock(docs+"/Work/Plan.txt", false)
	status, body = c.moveFile("Work/Plan.txt", "Work/May.txt")
	c.is("move after that", status, body, http.StatusOK, "")
}

func TestLateAndUnheard(t *testing.T) {
	c := started(t)
	tag := c.info("File", "Work/Plan.txt").ETag
	before := c.all()

	// The question for a token changes nothing, and takes nothing away from the faults.
	c.fake.Break(Faults{Unheard: 1})
	c.send("POST", web+"/_api/contextinfo", "")
	if status, _ := c.recycle("Work/Plan.txt", tag); status != 0 {
		t.Errorf("an answer came: %d", status)
	}
	c.same("a request that never came", before)

	const by = 200 * time.Millisecond
	c.fake.Break(Faults{Late: 1, LateBy: by})
	sent := time.Now()
	if status, _ := c.recycle("Work/Plan.txt", tag); status != 0 {
		t.Errorf("an answer came: %d", status)
	}
	if _, there := c.fake.Has(docs + "/Work/Plan.txt"); !there && time.Since(sent) < by {
		t.Error("it was not late")
	}
	c.until("the late request is done", func() bool { return len(c.fake.Bin()) == 1 })
	if d := time.Since(sent); d < by {
		t.Errorf("it was done after %v", d)
	}

	// The same for one that is done, and of which nobody hears.
	c.fake.Restore(c.fake.Bin()[0].ID)
	tag = c.info("File", "Work/Plan.txt").ETag
	c.fake.Break(Faults{Lost: 1})
	if status, _ := c.recycle("Work/Plan.txt", tag); status != 0 || len(c.fake.Bin()) != 1 {
		t.Errorf("%d, and in the bin: %+v", status, c.fake.Bin())
	}

	// A large folder takes its time, and is in both places until it is done.
	c.fake.Restore(c.fake.Bin()[0].ID)
	c.fake.Break(Faults{Both: 2 * by})
	id := c.fake.ID(docs + "/Work")
	done := make(chan int)
	go func() {
		status, _ := c.moveFolder("Work", "Later")
		done <- status
	}()
	c.until("it is in both places", func() bool { return c.names("Work") != nil && c.names("Later") != nil })
	if c.fake.ID(docs+"/Work") != id || c.fake.ID(docs+"/Later") == id || c.fake.ID(docs+"/Later") == "" {
		t.Error("the number of the folder has to stay where it was until the end")
	}
	// What somebody saves meanwhile is not lost.
	c.fake.Put(docs+"/Work/Plan.txt", File{Data: []byte("third")})
	c.fake.Put(docs+"/Work/New.txt", File{Data: []byte("new")})
	if status := <-done; status != http.StatusOK {
		t.Errorf("the answer is %d", status)
	}
	if c.names("Work") != nil || !slices.Equal(c.names("Later"), []string{"New.txt", "Plan.txt"}) || c.fake.ID(docs+"/Later") != id {
		t.Errorf("there are %q and %q", c.names("Work"), c.names("Later"))
	}
	if data, _ := c.fake.Has(docs + "/Later/Plan.txt"); string(data) != "third" {
		t.Errorf("the file has %q", data)
	}
}

// until waits for something for a few seconds.
func (c *caller) until(what string, is func() bool) {
	c.t.Helper()
	for end := time.Now().Add(5 * time.Second); !is(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			c.t.Fatalf("never: %s", what)
		}
	}
}

func TestOddNamesInCalls(t *testing.T) {
	c := started(t)
	for _, name := range []string{"한글 #1 100% [a] & + 'b'.txt", "''.txt", "a')/x.txt", "100%25 (1),moveOperations=1.txt", "x~ {1};=@$!.txt"} {
		fold := strings.ReplaceAll(name, "/", "_")
		from, to := "Work/"+fold, "Work/to "+fold
		c.fake.Put(docs+"/"+from, File{Data: []byte(name)})
		status, body := c.moveFile(from, to)
		c.is("move "+from, status, body, http.StatusOK, "")
		if data, _ := c.fake.Has(docs + "/" + to); string(data) != name {
			t.Errorf("%s has %q", to, data)
			continue
		}
		status, body = c.recycle(to, c.info("File", to).ETag)
		c.is("delete "+to, status, body, http.StatusOK, "")
		bin := c.fake.Bin()
		if last := bin[len(bin)-1]; last.Path != docs+"/"+to || string(last.Data) != name {
			t.Errorf("in the bin: %+v", last)
		}
		// The same for a folder.
		c.fake.Folder(docs + "/Work/" + fold)
		status, body = c.moveFolder("Work/"+fold, to)
		c.is("move the folder "+fold, status, body, http.StatusOK, "")
		status, body = c.recycleFolder(to)
		c.is("delete the folder "+fold, status, body, http.StatusOK, "")
	}
	if names := c.names("Work"); !slices.Equal(names, []string{"Plan.txt"}) {
		t.Errorf("there are %q", names)
	}
	if all := c.fake.Strange(); len(all) != 0 {
		t.Errorf("strange: %q", all)
	}
}
