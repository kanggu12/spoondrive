# Commands

| Command | What it does |
|:---|:---|
| [`spoondrive`](#spoondrive-status) | the first steps, and once you are signed in the status |
| [`spoondrive login`](#spoondrive-login) | sign in, in a browser window |
| [`spoondrive logout`](#spoondrive-logout) | sign out on this computer |
| [`spoondrive ls`](#spoondrive-ls) | list the libraries you can open |
| [`spoondrive on`, `off`](#spoondrive-on-and-off) | show libraries in your folder, or remove them from it |
| [`spoondrive open`](#spoondrive-open) | open the folder in the file manager |
| [`spoondrive status`](#spoondrive-status) | show what is on and what is being read |
| [`spoondrive up`, `down`](#spoondrive-up-and-down) | start and stop the drive |
| [`spoondrive run`](#spoondrive-run) | run the drive in this terminal, or in a container |
| [`spoondrive folder`](#spoondrive-folder) | show or change where the libraries appear |
| [`spoondrive cache`](#spoondrive-cache) | show, limit or delete the copies on this disk |
| [`spoondrive log`](#spoondrive-log) | show recent events |
| [`spoondrive doctor`](#spoondrive-doctor) | check this computer for problems |
| `spoondrive completion bash`, `zsh`, `fish` | print the [completion script](install.md#completion) for a shell |
| `spoondrive version` | print the version |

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
fits only one: `finance/doc`, `reports` or `culture`. Capital letters do not matter, and a name with spaces works without quotes:
`spoondrive on human resources`. A name that fits several changes nothing and lists them. An empty name is refused, so a script with
an empty variable never turns on or off everything.

An address works in place of a name:

| Address | What it turns on |
|:---|:---|
| of a library, as the browser shows it | that library |
| of a folder in a library | that folder, as `Site/Folder`. It is in `spoondrive status`, and not in `ls`, which has whole libraries |
| a link made with Share or Copy link | the library or folder that it opens |
| of your own OneDrive for work, `https://contoso-my.sharepoint.com/...` | its files. It is a server of its own, so a window opens for it once |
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
the middle of a file read on. Your company decides how long a sign-in lasts.

| Option | What it does |
|:---|:---|
| `--browser PATH` | use this browser. It has to be Chrome, Edge, Chromium, Brave, Vivaldi or another one built on Chromium |
| `--stdin` | sign in without a window, with what is pasted or piped in. Where no window can be shown, `login` does so by itself: [a server without a screen](install.md#a-server-without-a-screen) |
| `--copy` | put the sign-in on the clipboard, as a code to paste where another computer waits for it, and keep it out of this drive |
| `--print` | write the sign-in to a pipe or a file, for another computer or a container, and keep it out of this drive |

Ctrl-C closes the window and leaves everything as it was.

## spoondrive logout

Deletes the sign-ins, the browser profile that was made for them, the list of libraries and the copies on this disk. The
libraries leave the folder. Which ones were on stays noted, and the next sign-in brings them back.

With several servers, an address signs out of only that one: `spoondrive logout contoso`. Its libraries leave the folder for good, and
the browser profile stays, because the others need it.

## spoondrive ls

```
$ spoondrive ls finance
  LIBRARY            ITEMS  CHANGED      STATE
  Finance/Documents  1,204  today 14:02  on
  Finance/Reports       88  Dec 19
```

With words, only libraries with all of them in their names. ITEMS counts files and folders, as SharePoint does. The list is up to
10 minutes old; `--refresh` asks SharePoint now. `--json` prints it for programs. A large company has hundreds of sites, and asking
all of them takes some seconds. Libraries that sites and Teams keep for themselves are left out. One that the search of SharePoint
does not know is missing here too, and `on` takes its address.

## spoondrive on and off

```
$ spoondrive on finance/doc design/assets
Finance/Documents is on: ~/SharePoint/Finance/Documents
Design/Assets is on: ~/SharePoint/Design/Assets
```

`on` starts the drive when it is down. `off` takes libraries out of the folder. A file that is open then can still be read to
its end. With several names, nothing changes unless all of them are found.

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

  FILE                    PARTS                     READ  BY
  Design/Assets/film.mp4  █████▒░░░░░░░░░░  78 of 240 MB  mpv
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

Two options are for programs that look after the drive. They print nothing when all is well, and the reason when it is not:

| Option | It ends with 1 unless |
|:---|:---|
| `--up` | the drive is up and answers |
| `--ready` | it is up, somebody is signed in, SharePoint answers, and everything that `run` was given is on |

## spoondrive up and down

`up` starts the drive. With systemd it then also comes up each time you sign in to the computer, and again after a crash.
`down` stops it and undoes that. While programs use the folder, `down` names them and changes nothing; `down --now` stops it
under them. Most often it is the terminal itself, after a `cd` into the folder.

A drive that hangs is restarted by systemd after a minute. `up` does so at once, also without systemd.

## spoondrive run

```sh
spoondrive run --others --server contoso.sharepoint.com --sign-in /etc/spoondrive/cookie finance/documents design/assets
```

Keeps the drive up until Ctrl-C or SIGTERM, and prints what happens. It is what [containers](containers.md) run, and also for a
system without systemd. The other commands work beside it.

With names, these libraries are on and no others. A name that cannot be found keeps nothing else from working: the drive says so
and tries again, after 15 seconds at first, and later every 10 minutes when SharePoint did not answer or every 6 hours when it knows no
such library. A restart or a new sign-in tries at once. Until then, a library that was on before and that the name
could mean stays on. Without names it stays with what `on` and `off` say.

| Option | What it does |
|:---|:---|
| `--server ADDRESS`, `--sign-in FILE` | sign in to this server with what is in the file: the output of `spoondrive login --print`, a request copied as cURL, or a Cookie header. A new one in the file is taken within seconds. SharePoint renews a sign-in that is used, and after a restart the renewed one goes on. After `spoondrive logout` it takes only a new one |
| `--none` | begin with no library on |
| `--cache SIZE` | how much the copies may take, as with `spoondrive cache size` |
| `--others` | let everybody on this computer read the folder, and not only who runs it. Without root, `/etc/fuse.conf` needs the line `user_allow_other` |

## spoondrive folder

Prints where the folder is. With a path it moves there: a new folder, or an empty one. A folder with files in it is refused.

## spoondrive cache

```
$ spoondrive cache
  Copies     118 MB of 5 GB
  Folder     ~/.cache/spoondrive/copies
```

What was read stays on this disk and opens again without SharePoint. When the limit is reached, the least recently used copies are
deleted first. `spoondrive cache size 10G` sets the limit, and `spoondrive cache clear` deletes all copies.

## spoondrive log

The last 20 lines of what happened: libraries turned on and off, sign-ins that ran out, answers that did not come, files that
could not be read. `--all` shows all of it, and `-f` goes on with new lines until Ctrl-C.

## spoondrive doctor

Checks FUSE, the folder, systemd, the browser, the space for copies, the drive and each sign-in, and says what helps against each
problem. It ends with 1 when there is one. `--json` prints the findings for programs.

## Output for programs

`ls`, `status` and `doctor` take `--json`. Colours, and the line that shows what is going on, are left out when the output goes
to a file or another program, and colours also when `NO_COLOR` is set. Errors go to the standard error.

| Exit code | What it means |
|:---:|:---|
| 0 | it worked |
| 1 | the command failed |
| 2 | the command was not understood |
| 3 | somebody has to sign in first |
| 4 | `run` found the drive up already |
