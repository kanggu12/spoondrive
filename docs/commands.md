# Commands

| Command | What it does |
|:---|:---|
| [`spoondrive`](#spoondrive-status) | the first steps for somebody new, and how everything stands for all others |
| [`spoondrive login`](#spoondrive-login) | sign in, in a window of your browser |
| [`spoondrive logout`](#spoondrive-logout) | sign out on this computer |
| [`spoondrive ls`](#spoondrive-ls) | the libraries that you can open |
| [`spoondrive on`, `off`](#spoondrive-on-and-off) | show libraries in your folder, and take them out |
| [`spoondrive open`](#spoondrive-open) | open the folder in the file manager |
| [`spoondrive status`](#spoondrive-status) | what is on, and what is being read |
| [`spoondrive up`, `down`](#spoondrive-up-and-down) | start and stop the drive |
| [`spoondrive folder`](#spoondrive-folder) | where the libraries show up |
| [`spoondrive cache`](#spoondrive-cache) | the copies of what was read, on this disk |
| [`spoondrive log`](#spoondrive-log) | what happened |
| [`spoondrive doctor`](#spoondrive-doctor) | check that everything is in place |
| `spoondrive completion bash`, `zsh`, `fish` | the script that completes commands and names |
| `spoondrive version` | the version |

`spoondrive help COMMAND` says more about one of them. A command that fails says why in one line, and under it what to type:

```
$ spoondrive on doc
spoondrive: 3 libraries match "doc"
  Design/Documents
  Finance/Documents
  People & Culture/Documents
Try: spoondrive on Design/Documents
```

## Names

A library is called `Site/Library`, as the web shows both, and that is also its path in the folder. A part is enough where it
fits only one: `finance/doc`, `reports` or `culture`. Capital letters do not matter. A name that fits several changes nothing and
lists them. An empty name is refused, so a script with an empty variable never turns on or off everything.

An address works in place of a name for `on`:

| Address | What it turns on |
|:---|:---|
| of a library, as the browser shows it | that library |
| of a folder in a library | that folder, as `Site/Folder` |
| a link made with Share or Copy link | the library or folder that it opens |
| of a site or a page in it | its library, or the list to pick from when it has several |

Put an address in quotes. It has characters that the shell would read as its own.

## spoondrive login

```
$ spoondrive login
  Window     opened Microsoft Edge
  Sign-in    Minji Kim, minji@contoso.com, contoso.sharepoint.com
  Libraries  14 in 6 sites
```

Opens a window of your default browser, waits until you are signed in and closes it. When the default browser is not built on
Chromium, such as Firefox, it takes Chrome, Edge, Chromium, Brave or Vivaldi instead. Up to 20 libraries are listed at once.
Without an address the sign-in leads to the SharePoint of your company. For another one give its address: `spoondrive login
contoso.sharepoint.com`, or `contoso` for short. When a sign-in ran out, the same command renews it, and programs that wait in
the middle of a file read on.

| Option | What it does |
|:---|:---|
| `--browser PATH` | use this browser. It has to be Chrome, Edge, Chromium, Brave, Vivaldi or another one built on Chromium |
| `--stdin` | read a Cookie header from the standard input, for [a server without a screen](install.md#a-server-without-a-screen) |

Ctrl-C closes the window and leaves everything as it was.

## spoondrive logout

Deletes the sign-ins, the browser profile that was made for them, the list of libraries and the copies on this disk. The
libraries leave the folder.
Which ones were on stays noted, and the next sign-in brings them back.

## spoondrive ls

```
$ spoondrive ls finance
  LIBRARY            FILES  CHANGED      STATE
  Finance/Documents  1,204  today 14:02  on
  Finance/Reports       88  Dec 19
```

With words, only libraries with all of them in their names. The list is up to 10 minutes old; `--refresh` asks SharePoint now.
`--json` prints it for programs. A large company has hundreds of sites, and asking all of them takes some seconds. Libraries that
sites and Teams keep for themselves are left out. One that the search of SharePoint does not know is missing here too, and `on`
takes its address.

## spoondrive on and off

```
$ spoondrive on finance/doc design/assets
Finance/Documents is on: ~/SharePoint/Finance/Documents
Design/Assets is on: ~/SharePoint/Design/Assets
```

`on` starts the drive when it is down. `off` takes libraries out of the folder. A file that is open then can still be read to
its end. Several names are all found first, and one that is wrong leaves everything as it was.

## spoondrive open

Opens the folder in the file manager, or with a name the folder of that library. On WSL that is the Explorer of Windows.

## spoondrive status

```
$ spoondrive status
  Account    minji@contoso.com, contoso.sharepoint.com
  Folder     ~/SharePoint
  Copies     118 MB of 5 GB

  LIBRARY            STATE        SPEED
  Design/Assets      reading  15.6 MB/s
  Finance/Documents  on

  FILE             PARTS                     READ  BY
  Assets/film.mp4  █████▒░░░░░░░░░░  78 of 240 MB  mpv
```

| State | What it means |
|:---|:---|
| `on` | it is in the folder |
| `reading` | something came from SharePoint in the last 5 seconds; SPEED is the average over them |
| `signed out` | the sign-in ran out. What was read before opens, and the rest waits for `spoondrive login` |
| `offline` | SharePoint does not answer. What was read before opens, and the rest goes on when it does |
| `waiting` | SharePoint asked for a pause, and all requests wait it out |
| `down` | the drive is down, and the library is there again after `spoondrive up` |

The second table has the files that are open or were read in the last minute. PARTS is a file from its start to its end: `█` was
read, `▒` in part, `░` not. BY names the programs that have it open. `--json` has the same and more; there `parts` has a 1 or a 0
for each 2 MB.

In a narrow terminal long names lose their middle, and then the columns leave that matter least.

## spoondrive up and down

`up` starts the drive. With systemd it then also comes up each time you sign in to the computer, and again after a crash.
`down` stops it and undoes that. While programs use the folder, `down` names them and changes nothing; `down --now` stops it
under them.

## spoondrive folder

Prints where the folder is. With a path it moves there: a new folder, or an empty one. A folder with files in it is refused.

## spoondrive cache

```
$ spoondrive cache
  Copies     118 MB of 5 GB
  Folder     ~/.cache/spoondrive/copies
```

What was read stays on this disk and opens again without SharePoint. When the limit is reached, the copies used longest ago
leave. `spoondrive cache size 10G` sets the limit, and `spoondrive cache clear` deletes all copies.

## spoondrive log

The last 20 lines of what happened: libraries turned on and off, sign-ins that ran out, answers that did not come, files that
could not be read. `--all` shows all of it, and `-f` goes on with new lines until Ctrl-C.

## spoondrive doctor

Checks FUSE, the folder, systemd, the browser, the space for copies, the drive and each sign-in, and says for each thing that is
not in order what helps. It ends with 1 when there is one. `--json` prints the findings for programs.

## Output for programs

`ls`, `status` and `doctor` take `--json`. Colours, and the line that shows what is going on, are left out when the output goes
to a file or another program, and colours also when `NO_COLOR` is set. Errors go to the standard error.

| Exit code | What it means |
|:---:|:---|
| 0 | it worked |
| 1 | it did not |
| 2 | the command was not understood |
| 3 | somebody has to sign in first |
