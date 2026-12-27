# Commands

| Command | What it does |
|:---|:---|
| [`spoondrive`](#spoondrive) | set everything up the first time, and show the status after that |
| [`spoondrive login`](#spoondrive-login) | sign in, in a browser window |
| [`spoondrive renew`](#spoondrive-renew) | choose what happens when a sign-in ends |
| [`spoondrive logout`](#spoondrive-logout) | sign out on this computer |
| [`spoondrive reset`](#spoondrive-reset) | start over, as after the installation |
| [`spoondrive ls`](#spoondrive-ls) | list the libraries that you can open |
| [`spoondrive on`, `off`](#spoondrive-on-and-off) | show libraries in your folder, or take them out |
| [`spoondrive open`](#spoondrive-open) | open the folder in the file manager |
| [`spoondrive find`](#spoondrive-find) | find files by name, type, age and size |
| [`spoondrive search`](#spoondrive-search) | find files by what is in them |
| [`spoondrive read`](#spoondrive-read) | print the text of a document |
| [`spoondrive status`](#spoondrive-status) | show what is on and what is being read |
| [`spoondrive up`, `down`](#spoondrive-up-and-down) | start and stop the drive |
| [`spoondrive run`](#spoondrive-run) | run the drive in the foreground, for containers and other service managers |
| [`spoondrive folder`](#spoondrive-folder) | show or change where the libraries appear: the folder, or the letter on Windows |
| [`spoondrive cache`](#spoondrive-cache) | show, limit or delete the copies on this disk |
| [`spoondrive log`](#spoondrive-log) | show recent events |
| [`spoondrive doctor`](#spoondrive-doctor) | check this computer for problems |
| [`spoondrive mcp`](mcp.md) | let agents and editors use spoondrive |
| `spoondrive completion bash`, `zsh`, `fish`, `powershell` | print the [completion script](install.md#completion) for a shell |
| `spoondrive version` | print the version |
| `spoondrive help COMMAND` | show what a command does, and its options. `man spoondrive` has all of it on one page |

A command that fails says why in one line, and what to try next:

```
$ spoondrive on doc
spoondrive: 3 libraries match "doc"
  Design/Documents
  Finance/Documents
  People & Culture/Documents
Try: spoondrive on Design/Documents
```

[Troubleshooting](troubleshooting.md) explains the messages in more detail. For a program, every command prints
[JSON](#output-for-scripts).

## Names and addresses

A library is called `Site/Library`, with the names that the web shows. That is also its path in the folder.

- **Part of a name is enough** if only one library matches: `finance/doc`, `reports` or `culture`. If several match,
  nothing changes and the command lists them.
- **Upper and lower case are the same**, and a name with spaces works without quotes: `spoondrive on human resources`.
- **An empty name is an error.** A script with an empty variable never turns everything on or off.

You can use an address instead of a name. Put it in quotes, because it contains characters that the shell treats as its
own.

| Address of | What `on` shows |
|:---|:---|
| a library, copied from the browser | that library |
| a folder in a library | only that folder, as `Site/Folder`. `spoondrive status` lists it; `ls` does not, because it lists whole libraries |
| a link from **Share** or **Copy link** | the library or folder that the link opens |
| your own OneDrive for work, `https://contoso-my.sharepoint.com/...` | your files. This is a separate server, so you sign in to it once |
| a site, or a page in it | its library. If the site has several, the command lists them for you to choose |

## spoondrive

```
$ spoondrive
spoondrive 0.6.1  SharePoint as a folder, signed in through your browser

  1  Sign in    in a browser window
  2  Choose     which libraries you want
  3  Open them  in ~/SharePoint

Press Enter to begin.

  Window     opened Microsoft Edge
  Sign-in    Minji Kim, minji@contoso.com, contoso.sharepoint.com
  Libraries  5 in 3 sites

     LIBRARY                     ITEMS  CHANGED
  1  Design/Assets                   2  Dec 24
  2  Design/Documents               14  Dec 19
  3  Finance/Documents           1,204  today 14:02
  4  Finance/Reports                88  Dec 19
  5  People & Culture/Documents     31  Dec 2

What do you want in ~/SharePoint? Type numbers, or part of a name.
> 3 1
Finance/Documents is on: ~/SharePoint/Finance/Documents
Design/Assets is on: ~/SharePoint/Design/Assets

More? Press Enter when you are done.
>

Open the folder now? [Y/n]
```

In a terminal, the logo stands above this. Without a command, spoondrive does what comes next. The first time that is
the sign-in and the choice of libraries. You can stop with Ctrl-C at any point, and the next `spoondrive` goes on from
there. When a sign-in expired, it offers to sign in again. When all is well, it shows [the status](#spoondrive-status).

At the `>` you can type:

| Type | What happens |
|:---|:---|
| `3`, `1 3` or `1-3` | these libraries of the list are on |
| a word, such as `finance` | the library with this word in its name is on. If there are several, you get them as a new list |
| an address from the browser | that library is on, or that folder: [Names and addresses](#names-and-addresses) |
| nothing, or `no` | you are done |

With more than 20 libraries, the list has the 10 that changed last, and a word finds the others. In a script, or when
the output goes to a file, spoondrive asks nothing. `spoondrive on` without a name brings the list back at any time.

## spoondrive login

```
$ spoondrive login
  Window     opened Microsoft Edge
  Sign-in    Minji Kim, minji@contoso.com, contoso.sharepoint.com
  Libraries  14 in 6 sites
```

Opens a window of your default browser and waits until you are signed in. If the default browser is not based on
Chromium, like Firefox, it uses Chrome, Edge, Chromium, Brave or Vivaldi instead. The window has its own browser
profile, so the first time you have to type your address and password there, even if you are signed in elsewhere. If no
library is on yet, you can [choose some](#spoondrive) right away.

Then the window says that you are signed in, and stays until you close it. Nothing waits for that. If you leave it open,
it closes when spoondrive needs its browser again: for the next sign-in, also [one without a window](#spoondrive-renew),
and for `spoondrive logout`.

Without an address you sign in to the SharePoint of your company. To choose another one, add its address:
`spoondrive login contoso.sharepoint.com`, or `contoso` for short.

Your company decides how long a sign-in lasts. When it has ended, [spoondrive renews it](#spoondrive-renew) while a
program reads. You can also run `login` again at any time: your address is filled in, the libraries that were on come
back at once, and programs that wait in the middle of a file continue.

```
$ spoondrive login
  Window     opened Microsoft Edge
  Sign-in    Minji Kim, minji@contoso.com, contoso.sharepoint.com
  Folder     ~/SharePoint, and 2 libraries are back
```

Before you are signed in, Ctrl-C closes the window and changes nothing.

| Option | What it does |
|:---|:---|
| `--browser PATH` | use this browser. It has to be Chrome, Edge, Chromium, Brave, Vivaldi or another one based on Chromium |
| `--stdin` | sign in without a window, with text that you paste or pipe in. On a computer without a screen, `login` does this by itself: [A server without a screen](install.md#a-server-without-a-screen) |
| `--copy` | sign in for another computer: put a code on the clipboard to paste there. This computer stays as it is |
| `--print` | the same, but write the code to a pipe or a file |

## spoondrive renew

```
$ spoondrive renew
* auto  sign in again without a window, and ask when Microsoft wants to see you
  ask   ask with a notification
  off   do nothing
```

Chooses what happens when your sign-in has ended and a program reads from the folder: `spoondrive renew ask`. The
program waits meanwhile, and reads on when you are signed in.

| Setting | What happens |
|:---|:---|
| `auto` | The browser signs in again without showing a window. This works as long as Microsoft remembers you there, and takes a few seconds. When Microsoft wants to see you, for a password or a second factor, it goes on like `ask` |
| `ask` | A notification says that your sign-in has ended. Its button opens the sign-in window, which tells you when you are done and can close it |
| `off` | Nothing. The program gets an error, and you run `spoondrive login` |

- **Only while something is read.** If nobody uses the folder, nobody signs in.
- **The notification** is one of Windows on Windows and WSL, and one of the desktop on Linux. A program that opens a folder waits 45
  seconds for you to press it, one that reads a file waits 2 minutes, and then it gets an error. The notification stays
  for half an hour, and goes away when you signed in another way.
- **After you pressed it**, programs wait again until you are done.
- **When Microsoft wants to see you every time**, `auto` stops trying without a window for a week, and asks you at once.
- **Only as you.** If the browser is signed in as somebody else, `auto` leaves your sign-in as it is.
- **In a container, with `spoondrive run`, and on a computer without a screen** there is no desktop, and this setting does
  nothing: [When the sign-in expires](containers.md#when-the-sign-in-expires).

## spoondrive logout

Deletes the sign-ins, the browser profile that spoondrive made for them, the list of libraries, and the copies on this
disk. The libraries leave the folder. spoondrive remembers which ones were on, and shows them again after the next
sign-in.

If you are signed in to several servers, add an address to sign out of only that one: `spoondrive logout contoso`. The
libraries of that server are then forgotten, and the browser profile stays because the other servers need it.

## spoondrive reset

```
$ spoondrive reset
This signs out of contoso.sharepoint.com, takes the libraries out of
~/SharePoint, and deletes the settings, the copies and the log on this computer.
Nothing on SharePoint changes.

Reset? [y/N] y
Signed out of contoso.sharepoint.com.
Deleted 118 MB of copies from this disk.
spoondrive is as it was after the installation.

Next: spoondrive
```

Takes spoondrive back to how it was after the installation, also when its settings are damaged. If programs use the
folder, it names them and changes nothing. Files that are not from spoondrive stay where they are, and so does a folder
that you chose with [`spoondrive folder`](#spoondrive-folder).

A drive that was started with [`spoondrive run`](#spoondrive-run), as in a container, stays up with nothing in it, and
the log stays. If `run` was given a sign-in or libraries, it takes them again. Programs outside of the container are not
seen.

| Option | What it does |
|:---|:---|
| `--yes` | do not ask, for scripts |
| `--now` | go on even if programs use the folder. They get an error |

## spoondrive ls

```
$ spoondrive ls finance
  LIBRARY            ITEMS  CHANGED      STATE
  Finance/Documents  1,204  today 14:02  on
  Finance/Reports       88  Dec 19
```

With one or more words, only libraries whose names contain all of them are listed. ITEMS is the number of files and
folders, as SharePoint counts them.

The list comes from the search of SharePoint and is up to 10 minutes old. In a large company with hundreds of sites, a
new one takes a few seconds. Libraries that SharePoint and Teams use internally are left out. A library that the search
does not know is missing as well; turn it on [by its address](#names-and-addresses).

| Option | What it does |
|:---|:---|
| `--refresh` | ask SharePoint now |

## spoondrive on and off

```
$ spoondrive on finance/doc design/assets
Finance/Documents is on: ~/SharePoint/Finance/Documents
Design/Assets is on: ~/SharePoint/Design/Assets
```

`on` shows libraries in the folder, and starts the drive if it is down. `off` takes them out. A file that a program has
open at that moment can still be read to its end. If you give several names and one of them is not found, nothing
changes.

## spoondrive open

Opens the folder in the file manager. With a name, it opens the folder of that library. On WSL the folder opens in
Windows Explorer.

## spoondrive find

```
$ spoondrive find budget 2026
   SIZE  CHANGED  FILE
  88 MB  Dec 19   Finance/Documents/2026 budget.xlsx
   2 MB  Nov 30   Finance/Documents/2026/Budget travel.xlsx

$ spoondrive find --in finance/documents --count-by type
  TYPE  FILES   SIZE
  csv       1    0 B
  docx      1   3 MB
  pdf       1   5 MB
  txt       1   29 B
  xlsx      1  88 MB
5 files, 96 MB, in 2 folders
```

Finds files and folders in all libraries that are on. All words have to be in the name or in the folders above it, up to
the name of the library, and one of them in the name itself. `*.docx` stands for a whole name. Without words, the newest
files come first.

**No folder is opened for this.** The first `find` asks SharePoint for all names in a library at once, which takes a few
seconds for a library with 5,000 files. They stay on this disk, and from then on SharePoint is only asked whether
something changed. After that, a search through 100,000 names takes 4 ms. If the names of a library are not here yet, or
may have changed since, a line under the answer says so, and from when they are. Without a network, `find` answers with
the names from before.

A script gets the rows on standard output. That there are more of them, or that a library is missing, is on standard
error: `50 of 120. More with -n 500`.

| Option | What it does |
|:---|:---|
| `--in PLACE` | only in this library or folder: a name, a path as `find` prints it, a path on this computer, or an address |
| `--type TYPES` | only these endings, such as `docx,pdf`. `folder` and `file` work too |
| `--newer TIME`, `--older TIME` | changed since then, or not since then: a day such as `2026-12-19`, or `7d`, `2w`, `3m` and `1y` ago |
| `--larger SIZE`, `--smaller SIZE` | at least or at most so large, such as `10M` |
| `--sort ORDER` | `best`, `newest`, `oldest`, `largest`, `smallest` or `name`. It is `best` with words, and `newest` without |
| `-n COUNT`, `--offset COUNT` | show so many instead of the first 50, at most 5,000 at a time, and pass over so many |
| `--count-by WHAT` | count the files and add up their sizes, by `type`, `folder`, `month` or `year` |
| `--here` | list what is in one folder, as it is on SharePoint now |
| `--wait SECONDS` | wait at most so long for names that are not here yet. Without it, a script waits up to 50 seconds, and `find` in a terminal until they are here |

## spoondrive search

```
$ spoondrive search travel costs
Finance/Documents/2026/Budget travel.xlsx  2 MB, Nov 30
  … Travel costs by quarter, without the summer party …
```

Finds files by what is in them, with the search of SharePoint. It has read all files that your account can open, also
PDFs, so nothing is downloaded. All words have to be in the file. `'"travel costs"'` finds exactly these words, and `OR`
between two words finds either. What was saved a few minutes ago may not be in there yet.

`--in`, `--type`, `-n` and `--offset` work as for [`find`](#spoondrive-find), with at most 500 files at a time.
SharePoint finds files only, so `--type folder` does not work here.

## spoondrive read

```
$ spoondrive read Finance/Documents/Plan.docx --about 'dates and costs'
```

Prints the text of a document: Word, Excel, PowerPoint, PDF, and every file that is text already. The file is a path as
`find` prints it, or one on this computer.

Only the parts of the file that have text in them are downloaded. A presentation of 325 MB took 8 requests, and a second
`read` takes none, because the text stays on this disk until the file changes.

| Option | What it does |
|:---|:---|
| `--about WORDS` | print only the passages that say the most about these words, 8,000 bytes at most. `-n` asks for more or less |
| `-n BYTES`, `--offset BYTES` | print so much, and begin there |

A tab stands between the cells of a table, and a line with its number or name before each page, slide and sheet.
Word documents end with their footnotes and comments, and slides with what the speaker noted. Of a document with more
than 8 MB of text, the first 8 MB are printed. When a part of a document could not be read, a line at the end says so.

Pictures have no text here, so a scan has none, and a file with a password gives none either. The old formats of Office
(`.doc`, `.xls`, `.ppt`) and mails (`.msg`) are not read here. [`search`](#spoondrive-search) finds words in some of
those too.

## spoondrive status

```
$ spoondrive status
  Account    minji@contoso.com, contoso.sharepoint.com
  Folder     ~/SharePoint
  Copies     118 MB of 5 GB

  LIBRARY            STATE        SPEED
  Design/Assets      reading  15.6 MB/s
  Finance/Documents  on

  FILE                    PARTS                     READ  BY
  Design/Assets/film.mp4  █████▒░░░░░░░░░░  78 of 240 MB  mpv
```

| State | What it means |
|:---|:---|
| `on` | the library is in the folder |
| `reading` | data arrived from SharePoint in the last 5 seconds. SPEED is the average over that time |
| `signed out` | the sign-in has ended. Files that you read before still open. The next program that reads something else [renews it](#spoondrive-renew), and so does `spoondrive login` |
| `offline` | SharePoint does not answer. Files that you read before still open, and the rest continues when it is back |
| `waiting` | SharePoint asked for a pause, and all requests wait until it is over |
| `down` | the drive is down. `spoondrive up` brings the library back |

The second table lists the files that are open or were read in the last minute. PARTS shows a file from its start to its
end: `█` was read, `▒` was read in part, and `░` was not read. BY names the programs that have it open. In a narrow
terminal, long names are shortened in the middle, and the less important columns are left out.

| Option | What it does |
|:---|:---|
| `--up` | for scripts: exit with 0 if the drive is up and answers, and with 1 if not |
| `--ready` | for scripts: exit with 0 if the drive is up and signed in, SharePoint answers, and every library that `run` was given is on |

`--up` and `--ready` print nothing when all is well, and the reason when it is not.

## spoondrive up and down

`up` starts the drive. On Windows, and on Linux with systemd, the drive then also starts each time you log in to the
computer, and again after a crash. If it hangs, it is restarted after a minute; `up` does so at once, also without systemd.

`down` stops the drive, and it no longer starts by itself. If programs are using the folder, `down` names them and
changes nothing. Most often that is your own terminal, after a `cd` into the folder.

| Option of `down` | What it does |
|:---|:---|
| `--now` | stop even if programs use the folder. They get an error |

## spoondrive run

```sh
spoondrive run --others --server contoso.sharepoint.com --sign-in /etc/spoondrive/cookie finance/documents design/assets
```

Runs the drive in the foreground until Ctrl-C or SIGTERM, and prints its events. [Containers](containers.md) use it, and
so can any service manager other than systemd. All other commands work while it runs.

With names, exactly these libraries are on. If one cannot be found, the others still work. The drive prints a message
and tries again: first after 15 seconds, then less and less often, up to every 10 minutes if SharePoint did not answer
and every 6 hours if there is no such library. A restart or a new sign-in tries again at once. Without names, the drive
shows what you chose with `on` and `off`.

| Option | What it does |
|:---|:---|
| `--server ADDRESS` | the server to sign in to. Goes together with `--sign-in` |
| `--sign-in FILE` | read the sign-in from this file: the output of `spoondrive login --print`, a request copied as cURL, or a Cookie header. If the file gets a new sign-in, the drive uses it within seconds |
| `--none` | start with no library on |
| `--cache SIZE` | limit the copies, like `spoondrive cache size` |
| `--others` | let every user of this computer read the folder. Unless you are root, `/etc/fuse.conf` has to contain the line `user_allow_other`. Linux only |

SharePoint extends a sign-in while it is in use. The drive keeps the extended one and goes on with it after a restart.
After `spoondrive logout` it only accepts a new one from the file.

## spoondrive folder

Prints the path of the folder. With a path, it moves the folder there: `spoondrive folder ~/Work`. The new place has to
be empty or not exist yet.

On Windows it prints the letter of the drive, and changes it: `spoondrive folder T:`. `spoondrive letter` is the same
command. The drive is `S:`, or another free letter if `S:` was taken the first time, and it keeps its letter from then on.

## spoondrive cache

```
$ spoondrive cache
  Copies     118 MB of 5 GB
  Folder     ~/.cache/spoondrive/copies
```

Everything that you read stays on this disk, and opens again without SharePoint. So do the lists of the folders that you
saw, which open at once after a restart. When the limit is reached, spoondrive deletes the copies that
were read only once first. A program that goes through a whole library then leaves in place what you open every day.

| Command | What it does |
|:---|:---|
| `spoondrive cache size 10G` | set the limit, in `G` or `M` |
| `spoondrive cache clear` | delete all copies. Nothing on SharePoint changes |

## spoondrive log

Prints the last 20 events: libraries that were turned on or off, sign-ins that expired and that the drive renewed, servers
that did not answer, and files that could not be read.

| Option | What it does |
|:---|:---|
| `-n COUNT` | print this many lines |
| `--all` | print the whole log |
| `-f` | keep printing new lines until Ctrl-C |

## spoondrive doctor

```
$ spoondrive doctor
spoondrive 0.6.1
  ok    FUSE       /dev/fuse and fusermount3
  ok    Folder     ~/SharePoint
  ok    Start      systemd keeps the drive up
  ok    Browser    Microsoft Edge
  ok    Copies     118 MB of 5 GB, and 299 GB are free on the disk
  ok    Drive      up since today 08:51
  FAIL  Account    signed out of contoso.sharepoint.com
                   Try: spoondrive login
spoondrive: 1 problem found
```

Checks FUSE or WinFsp, the folder, systemd, the browser, the disk space for copies, the drive and each sign-in. For every problem
it prints a command that helps. It exits with 1 if it finds one.

## spoondrive mcp

Offers all of this as tools to agents, editors and chat clients, which start it themselves:
[Agents and editors](mcp.md).

| Option | What it does |
|:---|:---|
| `--read-only` | offer only the tools that change nothing |

## Output for scripts

`--json` makes a command print its answer as JSON, and an error as well. It works with every command except `run`,
`completion` and `mcp`: [Scripts and programs](api.md) has the answers.

When the output goes to a file or another program, colors and progress messages are left out. `NO_COLOR` turns off
colors everywhere. Errors go to standard error.

| Exit code | What it means |
|:---:|:---|
| 0 | the command worked |
| 1 | the command failed |
| 2 | the command line was wrong |
| 3 | you have to sign in first |
| 4 | `run` found that the drive is already up |
