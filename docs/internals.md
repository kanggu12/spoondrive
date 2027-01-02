# Internals

- [The parts](#the-parts)
- [The sign-in](#the-sign-in)
- [Reading](#reading)
- [Saving](#saving)
- [Deleting and moving](#deleting-and-moving)
- [Speed](#speed)
- [Versions](#versions)
- [Copies](#copies)
- [Errors](#errors)
- [Names, words and search](#names-words-and-search)
- [The service](#the-service)
- [Where everything is](#where-everything-is)
- [Tests](#tests)

## The parts

| Package | What it does |
|:---|:---|
| `internal/sharepoint` | talks to a server: listings, pieces of files, the search for libraries, and changes in the folders that are open for them. What deletes, moves and restores is in `remove.go`: five requests, none of which is sent again when nobody knows what became of it |
| `internal/drive` | keeps listings, pieces in memory and on disk, versions, and what was saved and is not on the server yet. It knows nothing about SharePoint or the system |
| `internal/text` | takes the words out of documents: Office files, PDFs and plain text, and finds the passages about something |
| `internal/mount` | shows libraries as folders, with FUSE on Linux and WinFsp on Windows |
| `internal/signin` | opens the browser window and takes the cookies of the sign-in |
| `internal/explorer` | on WSL, asks Explorer which folders it shows, and has it read one of them again |
| `internal/service` | keeps running in the background, and answers the commands |
| `internal/cli` | the commands, and the list of what programs can ask for |
| `internal/mcp` | speaks MCP over standard input and output. It knows nothing about what the tools do |
| `internal/config`, `internal/place` | the settings, and the paths of all files |
| `internal/system` | what Linux and Windows do in different ways: locks, processes, terminals |
| `internal/setup` | the setup file for Windows. It does the same as `scripts/install.ps1`, and a test compares what the two leave behind |
| `internal/fakepoint` | a fake SharePoint for tests |

Commands read and write the settings themselves. The service only reads them, when a command tells it to. The two talk
HTTP over a Unix socket, in a folder that only its owner can enter.

[Agents](mcp.md) and [other programs](api.md) go through the same commands. A tool or a request becomes the command line
that a person would type, and its answer is what `--json` prints. The list in `internal/cli/programs.go` has all of them,
and tests compare it with the commands and with the tables of the guides.

## The sign-in

spoondrive starts the browser with a profile of its own and `--remote-debugging-pipe`. The browser then takes requests
through two pipes that only the process that started it has, so no port is opened. Four times a second, spoondrive asks
for the cookies. As soon as there is a `FedAuth` cookie for the server, it asks SharePoint with it who is signed in. If
an old cookie is refused there, the window stays open.

On Windows it is the same with two pipes of Windows. On WSL, the browser runs on Windows, and a Linux program can share
only standard input and output with it. A few lines of PowerShell start the browser with two Windows pipes, and pass on
what goes through them.

The profile is kept, so Microsoft recognizes the browser the next time.

The browser ends with the pipes, and a command is done long before a person has read that the sign-in worked. So
spoondrive hands the two pipes to a small process of its own, `spoondrive hold`, and goes on. That process shows the
last page and ends when the person closes the window. The page has an address of its own,
`spoondrive.localhost/signed-in`, which no network ever sees: the process answers the browser's request for it through
the pipe. While the window is open, it listens on the socket `window.socket` in the folder that has the sign-in. Whoever
needs the profile next, for a new sign-in or to delete it, connects there, and the window closes. If the process cannot
start, the window closes right after the sign-in.

### When it ends

A request that comes back as [signed out](#when-a-sign-in-has-ended) makes the service renew the sign-in, unless
[`spoondrive renew`](commands.md#spoondrive-renew) says otherwise. It starts the same browser with the same profile and
`--headless=new`, and opens SharePoint. As long as Microsoft remembers the person, that alone leads to new cookies. If
the browser stops at a page of another server for 10 seconds, that page waits for a person, and the browser is closed.
Other than that it has 40 seconds.

Then the service shows a notification. On Linux that is `notify-send`. On Windows and WSL a few lines of C#, compiled in memory by
the PowerShell of Windows, show one of Windows and wait for a press. Windows shows the name and the picture of a program
only if it knows both, so spoondrive has an entry for them in the registry of the user, below
`HKCU\Software\Classes\AppUserModelId`. `spoondrive reset` takes it away again.

There is one try without a window for each sign-in that has ended, and no more than 6 in a day. After two in a row that
came to a page for a person there is none for a week, because such a page can send a request to a phone. A person is
asked 3 times, 10 minutes apart, and then again after 4 hours. All of this happens only while a program waits for a file
or a folder. The limits hold after a restart too.

A new sign-in replaces only the one that has ended. If somebody signed out or signed in meanwhile, it is thrown away. The
browser starts with an empty page and is led to SharePoint through the pipe, because the address has the email in it, and
other people on the computer can read command lines.

A lock keeps the service and a `spoondrive login` from opening the same profile at the same time.

`scripts/signin.sh` and `scripts/signin.ps1` do the same on a computer without spoondrive. There, the page itself asks
SharePoint who is signed in, so the request takes the same way through the network as the browser. The result is one
line with the server and its two cookies, the same as from `login --print`. After that the window shows a page that the
script has in itself, and stays until the person closes it. The line is out before that, and `login --stdin` does not
wait for the end of the pipe once it has a whole line. Only Windows PowerShell 5.1 hands on what a program says when that
program has ended, and so the line arrives there after the window is closed. A company can forbid all of this with the
browser policy `RemoteDebuggingAllowed`. The browser then opens its window but answers nothing, and spoondrive continues
without a window.

### When a sign-in has ended

SharePoint answers with 403 in two cases: when a sign-in expired, and when you have no access to a folder. After a 403,
spoondrive therefore sends one request that every signed-in user may make. If that is refused too, the sign-in has
expired, and nothing else is sent with it until there is a new one. Because servers sometimes refuse for a moment,
spoondrive repeats this one request every minute.

## Reading

| What | How |
|:---|:---|
| A folder | one `PROPFIND` for everything in it. The listing is used for 30 seconds. After that a program waits for a new one, and gets the old one if the server does not answer within 2 seconds. Explorer, and a program that goes through many folders, get one of up to 10 minutes at once while the new one is fetched. So do all others while the server is slow, and those after the first 4 within 10 seconds |
| A name that is not in the listing | if the listing is older than 30 seconds, the folder is listed again before the answer is that there is no such file. That takes 2 seconds at most, and happens 4 times in 10 seconds. It does not happen for names that programs only try, such as `desktop.ini` and those with a dot in front |
| A file | pieces of 2 MB. If a program reads a file in order, the next 3 are fetched ahead. If several programs want the same piece, it is fetched once |
| A long file from start to end | after 16 MB in order, one request brings 4 pieces, and three such requests are ahead of the program |
| Many small files | once a program has read 3 files in the order of the folder, the next ones are fetched ahead: 4 at a time, and at most 16 in total. The same goes for folders. While requests wait for their turn, it is one at a time |
| Requests at the same time | 6 for each server. 5 of them are for files, so a folder still opens quickly while large files are read, and one of the 5 is kept free of the requests with several pieces, for small files |
| Requests in 5 minutes | at most 2,400 for each server. Microsoft takes 3,000 from one person, and slows down or blocks whoever sends more. The first 1,200 go out as fast as they can, and then 4 each second. Folders go before the contents of files, and what a program waits for goes before uploads, news of other people and the index of names. The count goes on after a restart |
| A pause that the server asks for (429, 503) | all requests to this server wait, also after a restart. Nothing is saved up meanwhile |
| Several drives of one person | Microsoft counts all programs of a person together, such as a drive on Windows, one in WSL and one on a laptop. It does not say how much is left, so each drive takes half after a pause, but not less than a quarter, and slowly more again: all of it after an hour at most |
| A broken connection, or an answer 408, 500, 502 or 504 | the request is repeated, 3 times |
| A server that sends nothing | the request ends after 60 seconds. A slow connection that still delivers data is not cut off |
| No network, or signed out | a read waits for up to 2 minutes, counted from when the server was lost, and then fails. Without a network, a folder that was not opened before comes from the [index of names](#names-words-and-search), and without one fails after a few seconds, or after about 10 if the network swallows the requests. When signed out, it waits for [the new sign-in](#when-it-ends). `spoondrive read` and the tool `read_file` answer a question, and wait less: some seconds for the network, and 20 for a sign-in |
| A signal to a program that waits | the program keeps waiting, unless the signal ends it |

SharePoint sends names with `[`, `]` and non-ASCII letters unescaped, which the standard does not allow. Strict readers
silently drop such files. spoondrive reads the listing as text and keeps them.

Every library has a hidden folder `Forms` with its own pages. The web does not show it, and neither does spoondrive.

## Saving

**Where.** Nothing can be changed until [`spoondrive write on`](commands.md#spoondrive-write) opens a folder. Three
places check this, each by itself: the mount before it takes anything from a program, the drive before it keeps
anything, and `internal/sharepoint` before a request goes out. A folder that is closed again is closed in all three
before the command is done.

**The outbox.** What programs write goes into files in `~/.local/state/spoondrive/outbox`, and programs see it in the
folder at once. When a program closes a file or calls `fsync`, its contents and a record of where it belongs are on the
disk before the program goes on. Both are written side by side, and the record gets its name last. So a power cut leaves
the whole new version or the one before it, and never half of one under the name of the file. If a program writes a
file anew that SharePoint does not have yet, the version before stays on the disk until that program is done with it, or
until SharePoint has something newer. With `{ one; two; } > file` each command closes the file at its end, and nobody can
tell whether another one follows. So if everything ends in between, both versions are there. After a crash the drive
continues from the records. What no program had closed by then comes back as `Name (recovered …)`.

| When | What goes out |
|:---|:---|
| 2 seconds after the last program closed it | the file. Programs save in several steps, and only the last one matters |
| a minute after the last change, while a program keeps it open | what is there. For a new file it is 5 minutes. Nothing goes out while it is empty and the version before is only here |
| 30 seconds after it was made | a new folder, or a file with nothing in it. File managers make them before somebody gives them a name |
| at once | everything, with `spoondrive send`, and when the drive stops |

Three files go out at the same time. A file goes after the folder that it is in. One of up to 64 MB takes one `PUT`, and
a larger one goes in parts of 16 MB. The parts appear on SharePoint as one file when the last one is there. After a
broken connection or a restart, the rest follows. If a folder was deleted on SharePoint while a file waited to go into
it, the folder is made again.

**Conflicts.** Each request says which version it takes the place of: `If-Match` with an ETag, or `If-None-Match: *` for
a file that must not be there yet. SharePoint refuses it with 412 if something else is there, and changes nothing. The
drive then sends the file under another name, `Name (conflict COMPUTER TIME)`, beside the other one.

The version is the one that the program has read, and not the newest that the drive knows of. An editor can show a file
for hours, and then save by writing a new file and renaming it. If somebody else saved in between, going by the newest
version would write over that. So the drive remembers which program has read which version, for 12 hours after the file
was closed. It does so in all folders, also in those that somebody opens for changes only later. A file manager or a
virus scanner that looks at the newer one changes nothing for the editor. What the editor saves after a conflict goes
into the copy that it got, until it reads the file again. If somebody opens that copy and works on it meanwhile, the
editor gets another one.

A program that writes to a name without reading the file, as an export or a copy does, takes the place of the version
that a listing here had. If somebody else has saved the file since then, or has made one with this name, what the program
writes goes beside it. That happens once for each version of somebody else: a report that is written anew each day takes
the place of that version the next time, and does not leave a copy each day. SharePoint writes something into Office
files that arrive there. The drive remembers what it has sent, also over a restart, and makes no copy because of that.

Among the programs of this computer, the last one that saves wins, as on any disk: all who have read a version go on
from the one that takes its place here. If two of them have read different versions of somebody elsewhere, they are kept
apart, and the one with the older version saves to a file of its own.

A program goes on while the drive starts again, as after an update, and so does what it has on the screen. So the drive
writes down which program has read which version: when it stops, right after a new version has gone out from here, and
otherwise every 10 seconds if there is something new. After the start it goes by that for each program that still runs.
One that has only got the same number from the system does not count.

This has limits. If the drive crashes, it does not know what was read in the last 10 seconds before that, and what such a
program saves can go beside a file that nobody else has changed. Some programs cannot be told apart: those of the host
when the drive is in a container, and those of Windows that open files of WSL.
For them the version counts that any of them has read last. And of the files in one library that nobody has open, the
drive remembers the last 50,000. SharePoint has the versions before in its version history in any case.

Parts of a large file cannot say which version they are for. The drive looks at the version before the first part, and
again right before the last one, which has only 64 KB so that it is there at once. That leaves a gap of less than a
second.

Two things look like the change of somebody else and are none, so the drive looks into the file before it says so:

- **The answer to a request got lost.** The drive remembers a checksum of each version that went out without an answer. If
  the server has one of them, the next version takes its place. And if a new file was deleted or renamed here meanwhile, the
  server is asked for 2 minutes whether it has the file, which then goes from there too. Its time has to be that of the
  request, to a few seconds, and the first request less than 10 seconds older than the deleting. Otherwise it can be one
  that somebody has uploaded by hand with the same in it. It stays, and a notification and the log say so.
- **SharePoint gives a file a new ETag by itself.** It does this some time after it got a picture or a document, when it
  notes what is in it. It also writes properties into documents of Office, which changes their size. The drive compares
  all bytes of a file. Of a document it leaves out only what SharePoint writes: the properties of the library, and who
  saved it when. Text, links, queries and the title all count. Custom properties do not, because SharePoint keeps the
  columns of the library there. If those are all that somebody else changed, no second file is made.

**Files and folders that somebody else moves.** SharePoint gives each a number that it keeps wherever it goes, and
listings have it. When something is missing from a folder, and a program here has it open, has read it or listens to it,
the drive asks for that number. If the answer is another path, everything that is known here goes there: files that wait
to go out, copies, and which program has read which version. The old path goes on working for those programs, and for
them only, for as long as they run and use it, and also after the drive has started again. That is so also when another
folder has the old name by then. Once there is a file with the same name in that, the old path could mean either, and
what the program saves goes beside the new file. Another program that makes a file at the old path gets a new file.

Nothing follows to a folder that is not open for changes. What was saved for it waits here, also over a restart, and goes out
once somebody opens the folder under its new name. For that, the drive notes the numbers of all folders above a file that
waits. So it finds the place also when a folder in between is gone, which is then made again. It looks when somebody opens a
folder, and every 10 minutes for as long as something waits.

If a program has read the file under the new name meanwhile and saves it too, both versions are kept. What counts is what that
program did last. One that has saved what waits, and has not read the other version since, goes on with its own.

**Folders that somebody else deletes.** If a program here has a file open in one, or has written something there that has
not gone out, the folder stays for that program, empty but for what it writes itself. No listing has it. Otherwise Word
stops at a window that asks where to save, because it makes the new version beside the old one. The folder is made again on
SharePoint when a program saves a file of a person there or makes a folder in it. The small files that programs put
beside a document do not do that.

**Documents that are open here.** Office and LibreOffice put a small file beside a document for as long as they have it open.
The drive sees that, and looks at the folder of the document as if a window showed it. If the document has another version
then, one more request asks who saved it. That is for up to 20 documents. A notification that others have saved or deleted
one of them comes at most every 30 minutes.

The drive locks nothing on SharePoint: a document that is merely open here would then be closed to everybody in the browser.

**What fails** is tried again after 5 seconds, then less and less often, up to once a minute, and every 10 minutes if
SharePoint refused it. If something on the way stops only uploads, as a proxy can, a notification says so, and a file of
up to 1 MB is tried again after a tenth of the time that this has lasted, larger ones every 10 minutes. Once one of them
gets through, the others follow at once. A file that somebody has open there is tried every 30 seconds. If the answers
of SharePoint about a file contradict each other ten times in a row, that counts as refused, so the drive never asks
without a pause.

**Programs save in many ways.** Many write a new file and rename it over the old one. The drive turns this into a new
version of the old file, so that its history, its links and its permissions stay. If a program moves the old file out of
the way first, it moves only on this computer, and comes back after a minute if nothing takes its place. Files that
programs make for themselves, such as `~$Plan.docx`, `.Plan.txt.swp`, `#Plan.txt#` or `x.tmp`, never go out. If somebody
elsewhere deletes the folder of such a file, the drive deletes it from this disk after a week without use, once the program
that made it has ended.

**A write that fails**, on a full disk for example, leaves a hole in the file. The program gets the error, and once more
when it closes the file. The drive does not send such a file: SharePoint keeps the last version that was whole. The
status names the file and the reason, and it goes out when it is saved once more.

**A folder that is closed** while something in it has not gone out would leave files that nobody finds. So the commands
stop there, and with `--now` the files move to `~/spoondrive-unsent`. The same happens when somebody else signs in: what
the first person saved never goes out in the name of the second. A file that cannot be moved stays in the outbox and in the
status. The drive tries again when it starts, and with `spoondrive send`.

**A note that the disk has damaged.** Beside each file that waits is a note with its name. If a note cannot be read, the
other files still go out. The next start puts the contents without a name into `~/spoondrive-unsent`, as `recovered` and
a number, and the log says so.

### When the folder that is open has another name

A folder on SharePoint has a number, which stays when somebody renames or moves it. When you open a folder for changes, the
drive writes down its number and those of all folders above it, one request for each. A listing that does not have the
folder any more, or has another number under its name, is the reason to ask SharePoint where it is. So is a restart.

If the path is as long as before and all folders above still have their numbers, only names have changed: the folder is
where it was, and the same people see it. The drive opens the new name too, writes that into the settings, and only then
takes along what waits here and what programs have in hand. It can stop at any moment of this and goes on after a restart.
If a folder above is another one, somebody has moved it, and nothing is opened without you. A folder in it that is open for
deleting by itself goes along in the same way.

If folders have traded their names, none of them can go to its new one while another one still has that here. So the drive
takes them along together: one steps aside, the others go one after the other, and that one goes last. If something waits
under one of the names that is from a folder outside of the ring, all of them wait until that has gone.

After a start, and after a time without a network, nothing goes out into such a folder before the drive has asked where it
is. What waits has the number of the folder in which it was saved, and does not go into another one that has the name by
now. A new file meets nothing on SharePoint that would tell it from one of the other folder. So the drive asks for the
number of the folder before it sends one, if the last answer is older than 30 seconds. For a file that has waited for its
turn for 5 seconds, as most do when you copy many at once, the answer may be 5 seconds old. It also asks for the number of
the folder that the file is in directly. Before it renames a folder, or deletes an empty one, it compares the number that
SharePoint has under that name with the one in its listing. If that is another folder, the program is told that it is in
use, and the next listing has the new one.

The name that you gave stays open. As long as nothing has it, no list shows it. Once another folder has it, the two have
nothing to do with each other any more: both are open, and each is closed by itself. If two open folders get the names
of each other, both stay open. A name that a folder had in between is closed when no program here knows a file by it and
nothing waits under it, or when another folder gets it.

## Deleting and moving

**Where.** Only in folders that were opened with `write on --delete`. The same three places check that. For each request
that changes something there is a permit, which names what it does: one for saving does not let a request out that deletes.
Requests that are not among those that spoondrive knows do not go out at all.

**Why something is deleted.** For one reason: a program asked for that file or that folder. Nothing is concluded from a
listing, a restart, a sign-in or a change of the settings, and the drive never makes two folders the same.

**What is deleted.** One file, or one folder with nothing in it. For a file, the request has the ETag of the version that
the drive showed when the program asked, and SharePoint refuses it if there is another one by then. For a folder,
SharePoint has to say that it is empty, also of what the account does not see. Everything goes into the recycle bin.

**What nobody has seen stays.** A version that somebody else saved is new until a program here has got it in the listing of
the folder, has read it, or has heard that it could not delete the file because of it. It is not deleted before that, nor in
the 5 seconds after that. A question for the name alone does not count, because the system asks that before everything
that a program does with a file. On Linux, `ls -l FILE` is such a question. `rm FILE` is then refused once, and works 5
seconds later. A file that somebody else has made can be deleted as soon as it was in a listing.

All that stays so when the file or its folder gets another name, after a restart, and after the library was off for a
while. For that the drive has the last listing of each folder on the disk. It has none of a folder that programs only
passed on their way through many, and none after `spoondrive cache clear`. What somebody else saves there while the
drive is down looks as if it had always been so. The drive compares versions by their number, size and time, and looks
into the file if only its tag is new.

**What comes before.** What was saved in the file goes to SharePoint first. So do new files of the same name, and new
files that the same program closed within the last minute, in all libraries: it may have made them out of the one that it
deletes. If the program has read that one, they count for as long as they are on their way, as a large ZIP file is. Windows
does not say which program deletes a file. There, what counts for that long is what any program has written that has read
the file.

If they are only behind others, as when a file manager copies a folder, the program goes on after 3 seconds. The file is
hidden, and deleted once they are all there, or after a minute if the program has never read it. A new file that somebody
renames or writes to meanwhile still counts. If one of them is refused, or if it takes more than 10 minutes, the file is
there again, and a notification says so. The same happens at once when somebody turns deleting off, and nothing deletes the
file later because of that order. A folder or another file that is to get the name of a hidden one waits up to 20 seconds
for it.

In each library, up to 50 files are hidden like that at a time. If there are that many, if another program has the file open
and can write to it, or if one of the new files or its folder has failed before, nothing is hidden. The program waits up to
20 seconds, and then hears that nothing was deleted.

**No answer.** Such a request goes out once. If no answer comes back, the drive looks whether the file is still there, and
says that it was deleted only if it is not. For a move, a note is on the disk before the request, with the number that
the file or folder has on SharePoint. The drive looks for that number in both places until it knows, also after a
restart, and takes it for not moved only minutes after the connection broke off. Until then, what a program saves in a
file that it has open waits on this computer, and other programs hear that the place is busy. The note serves only for
looking: no move goes out because of it.

**Programs that have it open.** What a program writes to a file that was deleted goes nowhere, as on any disk. If the file
stays after all, because somebody has it open for example, what was written to it meanwhile counts, also if the program has
closed it since. If the program had opened it before somebody else saved a newer version, this is a conflict like any other,
and what it writes goes into a file beside the other one. Only a new file that was deleted before SharePoint had answered to
its upload is gone here at once. If SharePoint has it and keeps it, it comes back with what had been sent.

**A save that deletes.** Many programs delete the old file and give its name to a new one, or make a backup first. If the
new file is there already, the old one waits until the new one has its name, and that is its next version. If the program
writes the new one after that, within a minute, the drive takes the old file out of the recycle bin again, and saves the
new version to it. Nothing else is ever restored.

**What a program has read** stays known when its file moves, so that a conflict is found under the new name too. A program
that knows only the old name keeps that as well: if another file is there by the time it saves, both stay.

**The brake.** After 100 files and folders in 10 minutes, in all libraries together, deleting is turned off in the
settings, and only `write on --delete` turns it on again. The times are on the disk, so a restart does not start the count
anew. If they cannot be written, nothing is deleted. A move into a folder without `--delete` counts too, because nobody
can take it back from there.

## Speed

Measured on the fake SharePoint, which delays each answer by the time at the top of the column. How long the real one
takes depends on the distance and on the folder. In a test with SharePoint Online, new listings took 0.3 to 1.2 seconds.

| | no delay | 20 ms | 150 ms |
|:---|---:|---:|---:|
| `ls` of a folder with 5,000 files | 0.14 s | 0.17 s | 0.44 s |
| the same again | 0.03 s | 0.03 s | 0.03 s |
| `find` over 10,000 files in 110 folders | 0.22 s | 0.80 s | 4.9 s |
| `cp -r` of 200 files of 40 KB | 0.14 s | 0.99 s | 6.8 s |
| `grep -r` over 1,000 files of 3 KB | 0.48 s | 4.7 s | 32 s |
| 1 GB from start to end | 1.3 s | 3.6 s | 21 s |
| the same again, from the copies | 0.7 s | 0.7 s | 1.2 s |
| 4 KB from a random place in 1 GB | 3 ms | 23 ms | 154 ms |

spoondrive 0.1.1, with 8 cores of an AMD Ryzen 9 9950X. All rows except the two with "again" start without copies. With
one request at a time, the 1,000 small files in the last column would take at least 150 seconds. Fetching ahead brings
that down to 32.

Since 0.6.0, a long file takes a quarter of the requests, and comes faster. With 330 ms before each answer, as far away
as SharePoint Online was in our tests, the fake one sent 3 GB in order at 62 to 72 MB/s. Before, it was 24 to 28.

## What others change

The drive knows which folders somebody looks at. For each library with such a folder it sends SharePoint one small
question: how many files there are, and when the last one was changed or deleted. If the answer is another than before,
the drive lists these folders again, and tells the windows what came, went or changed in them. The rest of the library
costs nothing.

| What | How often |
|:---|:---|
| The question, while somebody uses the folder | every 10 seconds |
| After 10 minutes, 1 hour and 3 hours without anybody | every 30 seconds, every minute and every 5 minutes |
| After a request that failed | every 30 seconds. When signed out, no window opens because of this, and the old sign-in is tried again after 5 minutes |
| Folders that are listed after one change | at most 8 for each library, and the one that you used last comes first |
| More than 8 folders at once, as in an editor with a project | in a library of up to 10,000 files and folders, the names, sizes and times of everything, in one or two requests. Only the folders in which something is new are listed. The next time is after 10 times as long as this took. In a larger library, the folders take turns |
| The same folder again | after 10 times as long as its listing took. If the changes were always elsewhere, or the folder cannot be listed, after 20, 40 and then 80 seconds |
| No folder is open | never |

If the folder itself was deleted, the windows are told so after the second answer that says that.

How the drive finds the windows and talks to them depends on the system:

- **Explorer with a drive letter** keeps the folder of a window open, and takes the news from the drive. If more than
  100 things changed, it reads the folder once more as a whole.
- **Programs of Linux** listen to a folder with inotify, as all file managers do. The drive reads in `/proc` who listens
  to one of its folders. It looks there only when a program has just listed one or listens already, and at most every
  second. FUSE has no way to tell those programs of a change on the server, because the kernel tells them only of what
  is done on this computer. So the drive starts a small process, `spoondrive herald`, which does on this computer what
  somebody else did on SharePoint: it makes the file, deletes it, or sets its time. The kernel tells the windows of
  that, and asks the drive to do it. The drive knows the process, does nothing, and says that it is done.
- **Explorer in `\\wsl.localhost`** hears nothing from Windows. After a program of Windows has listed a folder there, a
  PowerShell without a window asks Explorer which folders it shows. When something changed in one of them, also through
  a program of Linux, Explorer reads it again. The PowerShell ends when Explorer shows none of them any more and no
  program of Windows has listed one for 2 minutes.

What the herald asks for never reaches SharePoint, and nothing here is deleted by it. The drive says yes only to the one
thing that it has just told the process to do, and only if its own listing says that this is so already: a file that is
there cannot be deleted in this way. All else that the process asks for is refused, and so is a herald that another
drive has left behind.

If somebody else has moved the folder that a window shows, Explorer with a drive letter gets the news that it has another
name, and shows the new place. The kernel of Linux takes programs along: the herald renames the folder on this computer, which
the drive has already seen on SharePoint, and every shell and file manager in it is then in the new place. A shell listens to
nothing, so when a folder is missing the drive looks in `/proc` for programs that are in it. If a program has listed the
folder above in the same moment, the kernel knows the new name already, and has to forget it before it can take anybody
there. Of Explorer in `\\wsl.localhost`, the PowerShell without a window asks for the new folder.

What a window could not be told is told again after some seconds, as when a program held the folder at that moment. A
version that somebody else saved counts as seen, so that you can delete it, only when a window has heard of it and is
still open after that.

In a container, the drive does not see the programs outside, and tells them nothing. They see a change when they read the
folder again.

## Versions

When a file changes on SharePoint, it gets a new inode number, as if it had been replaced on this computer. A program
that has the old version open still sees the old size, and gets an error for pieces that it had not read yet. Pieces of
two versions are never mixed: each is stored under the ETag, size and date of its file, and each answer has to carry the
same ETag as the one before, no matter which program asked.

If a listing is older than 30 seconds when a program opens a file in it, the folder is listed again first. What a
program opens is therefore never older than that.

## Copies

Each piece is a file in `~/.cache/spoondrive/copies`, with a checksum. A damaged one is fetched again. Copies are
written after the program has received its data, so a slow disk does not slow down reading. If the disk is full, half of
the copies are deleted.

When the limit is reached, those that were read only once leave first, in the order in which they came. What was read
again stays, and so does what is wanted again soon after it left. (The method is S3-FIFO, by Yang and others, 2023.) We
replayed 90 days of made-up use of a library with 3,600 files, 20 files a day, with a program that reads all documents
once a week. With 5 GB of copies, 44% of what people opened was still on the disk. It was 38% when the ones used longest
ago left first, as before 0.6.0. With a program that reads everything every two weeks, it was 37%, and 28% before.

**Folders that are kept as a whole** have copies of their own, in `~/.cache/spoondrive/kept`, without a limit and with
nothing that makes them leave. Every 10 minutes the drive asks for three values of the library: how many items it has, and when one
was changed and deleted last. If they are the same, it reads nothing else, for up to an hour. If not, it goes through the lists of these
folders, fetches the pieces that are missing with one request at a time, and then deletes what no list names any more. A
piece has the number of its file and the version in its name, and not the path, so a folder with a new name costs
nothing. Before each request it waits up to 10 seconds for programs that are reading, and for as long as less than half
of the requests are left that may go out at once. It never asks anybody to sign in. A file that does not come is tried
again after half a minute, and then less and less often, up to every 10 minutes. Until a new version is here as a whole,
the one before stays, and opens when there is no connection. What was saved here comes 20 seconds after the last save, and
a file of 10 MB or more two minutes after it. What is saved within those two minutes comes together with the large file. In
a library with 20,000 items or more it is two minutes for all files. Somebody who goes on saving gets all of it every 10 minutes.

If SharePoint says twice in a row that such a folder is not there, or for an hour that your account may not see it while
the library itself answers, what was kept of it is deleted. A folder in it gets the same hour.

The lists of folders are among them, each with the time at which SharePoint gave it. After a restart, a list that is not
older than 30 seconds is used as it is. For an older one the drive waits up to 2 seconds for SharePoint, and then shows what
it has, except in [the cases above](#reading) in which it comes at once. A list with 5,000 files takes 7 ms
to read. When a folder is gone, or closed to the account, its list goes too.

## Errors

The drive reports a problem to programs with the error number that fits best:

| Problem | Error |
|:---|:---|
| the sign-in expired | `EKEYEXPIRED` |
| SharePoint did not answer | `ETIMEDOUT` |
| the account has no access | `EACCES` |
| the file changed while it was read | `ESTALE` |
| a program tried to change something in a folder that is for reading only, or to rename or delete what is on SharePoint where that is not on | `EACCES` |
| a program tried to delete or move a file that somebody has open or has just saved | `EBUSY` |
| the name is not possible on SharePoint | `EINVAL`, or `ENAMETOOLONG` |
| the disk with the outbox is full | `ENOSPC` |
| anything else | `EIO` |

Folders that are for reading only refuse with `EACCES` and not with `EROFS`, because Word, Excel and PowerPoint first ask
for the right to write. If the disk is read-only they give up, and if access is denied they open the file for reading.

Windows also has no words for most errors of Linux, and tells people that a device is not functioning. To its programs
the drive therefore reports every error of the table except a refusal as `EAGAIN`, which Windows shows as "The operation
could not be completed. A retry should be performed." Programs of Linux get the errors of the table.

The drive of Windows has other numbers, chosen for what Windows makes of them. An expired sign-in and no answer are
`ENETDOWN`, shown as "The remote system is not available." A refusal is `EACCES`, and anything else is `ECONNRESET`, "The
specified network name is no longer available." With `EIO`, Windows would speak of a broken device.

From Linux 6.19 on, the kernel turns errors of files that are already open into `EIO`. `spoondrive log` always has the
real reason. [Troubleshooting](troubleshooting.md#reading-files) lists the messages that people see.

## Names, words and search

**Libraries.** The search of SharePoint knows all libraries, also of sites that are in other sites, and sends 500 of them
in one answer. The answers come at the same time: thousands of libraries take about a dozen requests and a few seconds. Two of
the requests ask which files changed last, and which of them this person has changed, for the order of the list. If the
search leaves out all libraries, spoondrive asks each site. A site in an address is looked up at the server, because the
address of a folder looks the same.

**Names.** `find` and its tools ask an index of all names in a library. SharePoint sends them in one answer, with the
type, size and date of each: 4,700 of them in 3 to 5 seconds, where a walk through 1,100 folders takes 1,100 requests.
The index is kept on this disk, and used again while the mark of the library is the same. SharePoint changes this mark
with every change, and asking for it takes one small request, at most every 30 seconds. An index of 100,000 names takes
24 MB of memory, is read from the disk in 12 ms, and answers in 4 ms. When SharePoint does not answer, the index also says
what is in a folder that nobody opened before.

A program that goes through many folders, such as `ls -R`, gets them from the index too. For that the index needs the
ETag of each file, and SharePoint looks into every file to tell it. So these come afterwards, 500 in one request, and a
folder is taken from the index as soon as its own files have theirs. In a simulation with 2,000 folders, 20,000 files and
the limit of Microsoft, the first walk through all of them takes one to two minutes, and each one after that a second.

**Words.** Office files and PDFs have a table that says where each part is. spoondrive reads this table and then only
the parts with words in them, through the same pieces and copies as every program. The text is kept beside the copies
under the version of the file, so a changed file is read anew. If a page has no font in it, it has no text, and a scan
is given up after 20 such pages.

A document comes from somebody else, and a few kilobytes of it can unpack to terabytes or lead in circles. So there is an
end to everything: 8 MB of text, 256 MB out of an Office file, and 512 MB of work for a PDF. The worst files that we made
took 13 seconds and 320 MB of memory, and the drive went on beside them. Of 944 PDFs, 99.8% of the letters that
`pdftotext` of Poppler finds were there, and 99.95% of those here are in its text too.

**Passages.** `--about` cuts the text into paragraphs and ranks them with BM25, the usual formula of search engines.
Korean, Chinese and Japanese, which are not cut into words by spaces, count by pairs of letters.

**Search.** `search` hands the words to the search of SharePoint, for the libraries that are on, and takes its order.
This is one request for all libraries of a server, and one for each 500 results after that.

## The service

systemd starts the service with `Type=notify`, and expects a sign of life from it. If it is silent for a minute, or if
it crashes, systemd restarts it, up to 5 times in a minute. Without systemd, the service runs in the background until
the computer is turned off.

On Windows, a small process of its own does what systemd does: it starts the service when you sign in to the computer,
and again after a crash or a minute of silence, up to 5 times in a minute. The entry for it is below
`HKCU\Software\Microsoft\Windows\CurrentVersion\Run`, and `spoondrive down` takes it away. When the service ends, however
that happens, Windows takes the letter back at once.

After a crash, the new service first removes the old mount, which no program could use any more. Only one service runs
per user: it holds a lock that the system releases however the service ends. The lock file also contains the path of the
socket, for shells whose variables differ from those of the shell that started the drive.

The service notices when the computer has slept. The connections from before are of no use then, and it makes new ones,
reads the open folders again, and sends what waits, at once and then every few seconds until the network is back.

`spoondrive run` is the same service in the foreground. A small part next to it signs in from the file and turns on the
libraries that the command names. Every 10 minutes it asks the server whether the sign-in is still valid, so that
`spoondrive status --ready` is right even if nobody reads anything.

In a container, the libraries appear in a folder inside the volume and not directly on it. If a container is killed, it
leaves a broken mount behind. Docker and Kubernetes look at the volume before they start the next container, and would
fail if the broken mount were the volume itself.

## Where everything is

| Path | What is in it |
|:---|:---|
| `~/SharePoint` | the folder |
| `~/.config/spoondrive/config.json` | the settings: the folder, the limit of the copies, the accounts, which libraries are on, which folders are open for changes, and which are kept on this computer as a whole |
| `~/.config/systemd/user/spoondrive.service` | the unit for systemd, while the drive is up |
| `~/.local/state/spoondrive/sessions.json` | the cookies, on Windows encrypted |
| `~/.local/state/spoondrive/browser` | the browser profile. On WSL it is `%LOCALAPPDATA%\spoondrive\browser` on Windows, and for the Chromium snap of Ubuntu `~/snap/chromium/common/spoondrive` |
| `~/.local/state/spoondrive/extension` | the files of the [button for browsers](commands.md#spoondrive-extension), and beside it `extension.browsers`, which has the names of those that have it |
| `~/.config/google-chrome/NativeMessagingHosts/` | a file that tells the browser where spoondrive is, and the same for Edge and Chromium in theirs. On Windows that file is `%LOCALAPPDATA%\spoondrive\extension.json`, and the browsers find it in the registry, below `HKCU\Software\Google\Chrome`, `Microsoft\Edge` and `Chromium` |
| `~/.local/state/spoondrive/libraries.json` | the last list of libraries |
| `~/.local/state/spoondrive/renewal.json` | when the drive signed in by itself, and when it asked somebody, so that the limits hold after a restart. The sign-in is in it as a checksum only |
| `~/.local/state/spoondrive/requests.json` | how many requests may go to a server at once, so that the limit holds after a restart |
| `~/.local/state/spoondrive/given` | a checksum of the sign-in that `run --sign-in` used last, and its server |
| `~/.local/state/spoondrive/log` | the log, up to 2 MB |
| `~/.local/state/spoondrive/*lock` | locks, so that two commands do not write at the same time, two services do not run and the browser profile is open only once |
| `%LOCALAPPDATA%\spoondrive\icon.png` | on WSL: the picture of the notifications |
| `$XDG_RUNTIME_DIR/spoondrive/` | the socket of the service. If there is no such folder, the socket is next to the log |
| `~/.cache/spoondrive/copies` | the copies |
| `~/.cache/spoondrive/kept` | the folders that are kept on this computer as a whole, for each library |
| `~/.local/state/spoondrive/outbox` | what was saved and is not on SharePoint yet, for each library, and the numbers of its folders that are open for changes |
| `~/spoondrive-unsent` | files that could not be sent before their folder was closed. In the image, `/data/spoondrive/unsent` |

On Windows, all of it is in `%LOCALAPPDATA%\spoondrive`, which only you and the administrators can read. The browser profile
is `profile` there, so that a spoondrive on WSL, which has `browser`, can sign in at the same time.

The cookies are encrypted there with the data protection of Windows (DPAPI), whose key belongs to your account on this
computer. That helps when somebody gets a copy of the file, from a backup or a disk. It does not stop a program that runs
as you, because Windows decrypts the file for it as it does for spoondrive. When Windows cannot decrypt it any more, for
example after an administrator has reset your password, the drive stays as it is without a sign-in, and you sign in again.
If you had signed in to two companies, the first new sign-in begins the file anew, and the libraries of the other company
leave the folder until you sign in there too.

Only the owner can read these files. `XDG_CONFIG_HOME`, `XDG_STATE_HOME` and `XDG_CACHE_HOME` move them, and
`SPOONDRIVE_FOLDER` sets the folder for a drive that has no settings yet. In the image, everything is in
`/data/spoondrive`, and the folder is `/mnt/SharePoint`.

## The drive of Windows

Windows has a client for WebDAV of its own. It takes no file above 50 MB, and downloads a file as a whole before a
program gets any of it. spoondrive does not use it. The drive goes through
[WinFsp](https://github.com/winfsp/winfsp) (Windows File System Proxy, Copyright (C) Bill Zissimopoulos) to the same
service as on Linux, with the same pieces, copies and sign-in, and has no limit for the size of a file.

- **It is a drive in the network**, `\\spoondrive\` with your name. Explorer then treats its files as far away, and the
  search of Windows does not go through them.
- **Only you can read it.** The files carry the permissions of the person who started the drive, so that others on the
  same computer find the name in the network and are refused.
- **Names work in any case**, as everywhere on Windows, and show up as SharePoint writes them.
- **A program that waits holds up no other.** Up to 128 questions of Windows are answered at the same time, so that folders
  still open while many reads wait for SharePoint.
- **Changes are refused** outside of the folders that are open for them, with "Access is denied". Inside of them, programs
  save, delete and move as on Linux. Windows asks first whether a file may be deleted, and tells the program that answer
  only. If SharePoint refuses it after that, the file shows up again, and a notification says why.
- **The menu of Explorer** has "Open in browser" for files and folders on the drive. Two keys below
  `HKCU\Software\Classes` say so, `*\shell\spoondrive` and `Directory\shell\spoondrive`. The drive writes them when it
  starts, with its letter, and `spoondrive down` takes them away.
- **The free space** of the drive is that of this computer while a folder is open for changes, because what is saved waits
  here first. Otherwise it is a large number that means nothing.
- **Marks on files stay behind.** SharePoint has no place for the attributes of Windows, for its permissions, and for the
  note that a file came from the Internet. Programs may set them, and nothing comes of it.

Measured on a Windows Server 2025 of GitHub, with a fake SharePoint on the same computer: the letter appears after 12 ms,
1 MB at the end of a file of 5 GB takes 8 ms, reading in a row reaches about 1,000 MB/s, and a folder with 5,000 files
opens in 0.15 seconds, and in 6 ms the next time.

## Tests

The tests mount folders, delete copies and kill services. They therefore run on a copy of the repository, in a container
that is deleted afterwards and has no access to the folders of the computer or to the network.

| Command | What it runs |
|:---|:---|
| `make test` | all tests as an ordinary user, and those of the mount as root as well |
| `make window` | the sign-in with a real Chromium |
| `make check` | gofmt, `go vet`, staticcheck, shellcheck, the checks of the release numbers, and then `make test` |
| `make chart` | the Helm chart: `helm lint`, the schemas of Kubernetes, and values that the chart has to refuse |
| `.github/workflows/windows.yml` | on GitHub, because it needs Windows: the tests on a drive letter, a window of Explorer on a folder of WSL, and a release as people install it, on Windows Server 2022 and 2025 and on Windows 11 for ARM, from the installation to the removal |
| `make packages` | the packages of `make snapshot`, installed and removed on seven distributions |

The fake SharePoint has the same quirks as the real one, and refuses the same requests. Tests can make it slow, let it
ask for pauses, drop connections, or send a sign-in page instead of a file.
[CONTRIBUTING](../.github/CONTRIBUTING.md#try-it-without-a-sharepoint) shows how to use it by hand.
