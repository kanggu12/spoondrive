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
| [`spoondrive write`](#spoondrive-write) | choose the folders that programs can save in |
| [`spoondrive send`](#spoondrive-send) | send saved files to SharePoint now |
| [`spoondrive offline`](#spoondrive-offline) | keep whole folders on this computer |
| [`spoondrive open`](#spoondrive-open) | open the folder, or what a link leads to, in the file manager |
| [`spoondrive extension`](#spoondrive-extension) | add a button to Chrome and Edge that opens what you see on SharePoint |
| [`spoondrive web`](#spoondrive-web) | open a file or a folder in the browser |
| [`spoondrive find`](#spoondrive-find) | find files by name, type, age and size |
| [`spoondrive search`](#spoondrive-search) | find files by what is in them |
| [`spoondrive read`](#spoondrive-read) | print the text of a document |
| [`spoondrive status`](#spoondrive-status) | show what is on and what is being read |
| [`spoondrive up`, `down`](#spoondrive-up-and-down) | start and stop the drive |
| [`spoondrive run`](#spoondrive-run) | run the drive in the foreground, for containers and other service managers |
| [`spoondrive folder`](#spoondrive-folder) | show or change where the libraries appear: the folder, or the letter on Windows |
| [`spoondrive tray`](#spoondrive-tray) | show or hide the icon in the taskbar of Windows |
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
| a file | the folder that it is in |
| a link from **Share** or **Copy link** | the library or folder that the link opens |
| your own OneDrive for work, `https://contoso-my.sharepoint.com/...` | your files. This is a separate server, so you sign in to it once |
| a site, or a page in it | its library. If the site has several, the command lists them for you to choose |

## spoondrive

```
$ spoondrive
spoondrive 0.18.0  SharePoint as a folder, signed in through your browser

  ● Sign in   in a browser window
  ○ Choose    the libraries that you want
  ○ Open      ~/SharePoint

  Press Enter to begin.

  ● Sign in ─── ○ Choose ─── ○ Open

  Window     opened Microsoft Edge
  Sign-in    Minji Kim, minji@contoso.com, contoso.sharepoint.com
  Libraries  5 in 3 sites

  ✓ Sign in ─── ● Choose ─── ○ Open

     LIBRARY                     CHANGED
  1  Design/Assets               Dec 24
  2  Design/Documents            Dec 19
  3  Finance/Documents           today 14:02
  4  Finance/Reports             Dec 19
  5  People & Culture/Documents  Dec 2

  Which ones do you want in ~/SharePoint? Type it like this, and press Enter:

    2           one of them
    1 3         several, with a space or a comma between
    1-3         all from 1 to 3
    assets      those with this word in their name
    https://…   any other, by its address from the browser

  Your choice › 3 1

  ✓ Finance/Documents is on   ~/SharePoint/Finance/Documents
  ✓ Design/Assets is on       ~/SharePoint/Design/Assets

  2 libraries are in ~/SharePoint now. Type more, or press Enter when you are done.

  Your choice ›

  ✓ Sign in ─── ✓ Choose ─── ● Open

  Open ~/SharePoint now? [Y/n]
```

In a terminal, the logo stands above this. Without a command, spoondrive does what comes next. The first time that is
the sign-in and the choice of libraries. You can stop with Ctrl-C at any point, and the next `spoondrive` goes on from
there. When a sign-in expired, it offers to sign in again. When all is well, it shows [the status](#spoondrive-status).

At `Your choice` you can type:

| Type | What happens |
|:---|:---|
| `3`, `1 3`, `1,3` or `1-3` | these libraries of the list are on. If one of the numbers is not in the list, nothing changes, and you can type again |
| a longer number, such as `2026` | like a word: the library with this number in its name is on |
| a word, such as `finance` | the library with this word in its name is on. If there are several, you get them as a new list, with numbers of its own |
| an address from the browser | that library is on, or that folder: [Names and addresses](#names-and-addresses) |
| nothing, or `no` | you are done |

With more than 20 libraries, the list has the 10 that changed last. Those where you have changed something come first,
and a word finds the others. In a script, or when the output goes to a file, spoondrive asks nothing. `spoondrive on`
without a name brings the list back at any time.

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

After the next sign-in, all folders are for reading only until you [open them](#spoondrive-write) again. If files that you
saved are not on SharePoint yet, `logout` names them and changes nothing.

| Option | What it does |
|:---|:---|
| `--now` | go on even if files are not on SharePoint yet. They [stay on this computer](#files-that-are-not-on-sharepoint-yet) |

## spoondrive reset

```
$ spoondrive reset

  Starting over does this:

    • signs out of contoso.sharepoint.com
    • takes the libraries out of ~/SharePoint
    • deletes the settings, the copies and the log on this computer

  Nothing on SharePoint changes.

  Reset? [y/N] y

  ✓ Signed out of contoso.sharepoint.com
  ✓ Deleted 118 MB of copies from this disk
  ✓ spoondrive is as it was after the installation

Next: spoondrive
```

Takes spoondrive back to how it was after the installation, also when its settings are damaged. If programs use the
folder, or files that you saved are not on SharePoint yet, it names them and changes nothing. Files that are not from spoondrive stay where they are, and so does a folder
that you chose with [`spoondrive folder`](#spoondrive-folder). The [button](#spoondrive-extension) leaves the browsers too.

A drive that was started with [`spoondrive run`](#spoondrive-run), as in a container, stays up with nothing in it, and
the log stays. If `run` was given a sign-in or libraries, it takes them again. Programs outside of the container are not
seen.

| Option | What it does |
|:---|:---|
| `--yes` | do not ask, for scripts |
| `--now` | go on even if programs use the folder, which get an error, or files are not on SharePoint yet, which [stay on this computer](#files-that-are-not-on-sharepoint-yet) |

## spoondrive ls

```
$ spoondrive ls finance
  LIBRARY            CHANGED      STATE
  Finance/Documents  today 14:02  on
  Finance/Reports    Dec 19
```

With one or more words, only libraries whose names contain all of them are listed. CHANGED is the day of the last change
in the library, by anybody. It is empty if that was long ago, and for a folder that you turned on by its address.

The list comes from the search of SharePoint, with the sites that are in other sites, and is kept for a day. If no name
in it has your words, `ls` and `on` get a new one, which takes a few seconds in a company with thousands of libraries.
Libraries that SharePoint and Teams use internally are left out. The search hears of a new library after some minutes or
hours; until then, turn it on [by its address](#names-and-addresses).

| Option | What it does |
|:---|:---|
| `--refresh` | ask SharePoint now |

## spoondrive on and off

```
$ spoondrive on finance/doc design/assets
✓ Finance/Documents is on: ~/SharePoint/Finance/Documents
✓ Design/Assets is on: ~/SharePoint/Design/Assets
```

`on` shows libraries in the folder, and starts the drive if it is down. `off` takes them out. A file that a program has
open at that moment can still be read to its end. If you give several names and one of them is not found, nothing
changes.

If files that you saved in a library are not on SharePoint yet, `off` names them and changes nothing.

The address of a folder turns on that folder alone, which then is a library of its own in `~/SharePoint`.

| Option of `on` | What it does |
|:---|:---|
| `--whole` | with the address of a folder, turn on the library that it is in |

| Option of `off` | What it does |
|:---|:---|
| `--now` | go on all the same. The files [stay on this computer](#files-that-are-not-on-sharepoint-yet) |

## spoondrive write

```
$ spoondrive write on Finance/Documents/Plans
Programs can now save in ~/SharePoint/Finance/Documents/Plans
Everybody who can open this folder on SharePoint sees what is saved there. What
is there already can be changed, and not renamed or deleted.

$ spoondrive write on --delete Finance/Documents/Plans/Drafts
Programs can now save, rename, move and delete in ~/SharePoint/Finance/Documents/Plans/Drafts
What they delete goes to the recycle bin of SharePoint and stays there for 93 days:
https://contoso.sharepoint.com/sites/finance/_layouts/15/RecycleBin.aspx

$ spoondrive write
  FOLDER                          PROGRAMS CAN
  Finance/Documents/Plans         save
  Finance/Documents/Plans/Drafts  save, rename, move, delete

$ spoondrive write off Finance/Documents/Plans
Finance/Documents/Plans is for reading only again.
```

Everything is for reading only until you open a folder with `write on`. Then every program can add files and folders in
it and in the folders below it, and change the files that are there. All other folders stay for reading only. A program
that wants to save there gets "permission denied", and `spoondrive log` has the folder and the name of the program. It has
nothing about a program that opens a file for reading and writing in one step, since most of those only want to read.

FOLDER can be:

- its whole path, as [`find`](#spoondrive-find) prints it
- the same path on this computer
- its name, if it is in the folder that you are in, and `.` for that one itself
- an address copied from the browser, in quotes

Other commands take parts of names. `write on` does not, so that it never opens more than you meant. The whole name of a
library opens all of it. An address does not: one that names no folder is refused.

If a library is on, and a folder in it is on by its own address as well, each of the two has settings of its own.

`write on` alone lets programs save. With `--delete` they can also rename, move and delete what is on SharePoint, in this
folder and in the folders below it. `write on` without it takes that away again:

| You type | While this is open | What you get |
|:---|:---|:---|
| `write on --delete Plans/Drafts` | `Plans` for saving | deleting in `Plans/Drafts` only |
| `write on Plans` | `Plans/Drafts` for deleting too | saving in all of `Plans`, and no deleting |
| `write on Plans/Drafts` | `Plans` for deleting too | nothing changes, and it says why: `Drafts` is a part of `Plans` |
| `write off Plans/Drafts` | `Plans` for saving, `Plans/Drafts` for deleting too | nothing changes, and it says why. `write on Plans/Drafts` ends the deleting |
| `write off Plans` | the same | both are closed |

After 100 files and folders in 10 minutes, in all libraries together, deleting stops: that is mostly a slip, such as `rm`
in the wrong folder. The recycle bin of SharePoint has them. It stays off, also after a restart, until you type
`write on --delete` with a folder again. Then it is on in that folder only. Requests that SharePoint refused do not count.

`write off` closes a folder, and without a name all of them. A program that still has a file open there can read it, and
gets "permission denied" when it goes on writing.

| What programs do | What happens |
|:---|:---|
| save a new file, or a new folder | it is on SharePoint a few seconds after the program closes it |
| change a file and save it | the same, and the version before stays in the version history of SharePoint |
| keep a file open for long | it goes out at the first pause: a minute without a change, or 5 minutes for a new file |
| rename, move or delete something that is on SharePoint | with `--delete`, [it happens there too](#deleting-moving-and-renaming). Otherwise the program gets "permission denied" |
| make files for themselves, such as `~$Plan.docx` or `x.tmp` | they stay on this computer |
| make a file whose whole name is 8 digits or letters from A to F, such as `00012345` | Excel does that while it saves, so it goes out after 10 minutes. A date, such as `20261228`, goes out at once |

**Nothing is lost on the way.** A file is on this disk before the program that saves it goes on, and stays there until
SharePoint has it: over a restart, without a network, and while you are signed out.

**Nobody's work is written over.** If somebody else changed the file since you opened it, their version stays, and yours
is saved beside it as `Plan (conflict minji-pc 2026-12-28 14.02.31).docx`. If you go on in the same window, that goes into
your copy too. Compare the two and keep what you need. The drive has to know which version a program has read, and there
are cases in which it cannot, such as a program of Windows that opens files of WSL: [Conflicts](internals.md#saving) names
them. What was there before is then in the version history of SharePoint.

A notification tells you when that happens and who it was, and another one when SharePoint does not take a file. The
button opens the folder. `spoondrive status` lists both kinds of files. [Working in one folder with
others](#working-in-one-folder-with-others) has what else you hear of.

A file can be as large as SharePoint takes them, 250 GB. One of more than 64 MB goes out in parts, and appears for
others when all of it is there.

### Working in one folder with others

In a folder that you opened with `write on`, your programs go on with what they have open, whatever others do with it:

| What somebody else does | What happens here |
|:---|:---|
| has a document open that you open too | a notification says who. What you save waits until they close it, and another notification says when it is on SharePoint |
| saves a document that you have open | a notification says who, before you save yours. If you save too, [both versions are there](#spoondrive-write) |
| renames or moves a file or a folder that you work in | your programs go on there under the old path, and what you save is the next version of the file in its new place. If somebody puts a file of the same name in the old place, what you save goes beside that one. Windows of Explorer and of file managers go along, and on Linux a shell does too |
| moves it to where you did not allow saving | nothing from here follows. What you save goes to SharePoint under the old path, as a new file |
| deletes a document that you have open | what you save puts it back under its name |
| deletes a folder that you work in | it stays for the programs that work in it, and for nobody else. When you save a file or make a folder there, it is on SharePoint again, with that in it |
| renames the very folder that you opened with `write on`, or a folder above it | it stays open under its new name, for deleting too if you allowed that. What you save goes there, and `spoondrive write` shows the new name |
| moves that folder into another one | other people may see it there, so what you save stays on this computer until you say that it may go there: with **Save there** on the notification, or with the command that `spoondrive status` ends with. Your programs go on there then. If somebody makes another folder with the old name, that one is open too, and what you save from then on goes there. What you saved before waits for the folder that you saved it in |
| deletes that folder | what you save stays on this computer. `write on` with the folder above it brings the folder back, with what you have saved |

The name with which you opened a folder stays open too. If your team renames `Plans` to `Plans 2026` each winter and makes a
new `Plans`, you can save in both. `spoondrive write` lists both, and `write off` closes the one that you name.

**Save there** keeps what you allowed in the folder, deleting too. `write on` with the new place is for saving, and with
`--delete` for deleting too, as always. The command in `spoondrive status` has `--delete` if you had allowed that. After
either of them the old place is not in the list any more.

All this is about folders in a library that is on. If you turned on a single folder by its address and somebody renames
that one, it is `not there` in `spoondrive status`. Turn it on again with its new address, and open it with `write on` if
you want to save there.

"Open" is what Word, Excel, PowerPoint and LibreOffice say by putting a file such as `~$Plan.docx` beside the document.
Notifications about what others save and delete are for those. The rest is for all programs. A notification about something
that was moved or deleted comes only if you have it in use.

**To write in one document at the same time**, open it in the browser: with the button of the notification, with
[`spoondrive web`](#spoondrive-web), or on Windows with **Open in browser** in the menu of Explorer. In Windows 11 that is
under **Show more options**.

### Deleting, moving and renaming

In a folder that you opened with `--delete`, this happens on SharePoint before the program goes on:

- **What is deleted goes to the recycle bin of the site**, and stays there for 93 days. `write on --delete` prints its
  address. Put things back there, in the browser.
- **Only what you saw goes.** If somebody saved the file a moment ago, it stays, and the program hears that it is busy.
  So does a file that somebody has open, you included.
- **What you saved goes to SharePoint first**, so that the file in the recycle bin has all of it. If a program moves a
  file to another library, or packs it into a ZIP file, the new one has to be on SharePoint before the old one is
  deleted.
- **A folder goes when it is empty.** `rm -r` and Explorer delete what is in it one by one, and each file is a request. A
  folder with many files is faster to delete in the browser, and is one thing in the recycle bin then.
- **Nothing is deleted or moved later.** Without a network or a sign-in the program gets an error, and everything stays as
  it is. Only a file that gets the name of a backup beside it, such as `Plan.bak` or `Plan.docx.old`, has its new name on
  SharePoint up to a minute later: many programs save like that, and a new `Plan.docx` in that minute is its next version.
  If SharePoint cannot do it then, the file has its old name again, and a notification says so. And if you delete or
  rename a new file while nobody knows whether SharePoint received it, it is deleted there once the network is back.
- **Moving keeps the history.** A file that gets another name or another folder in the same library stays the same file,
  with its versions, links and permissions. Between two libraries, programs copy it and delete the old one.
- **Moving writes over nothing.** If a file on SharePoint has the new name, delete that one first.
- **A program that saves by deleting the old file** makes a new version of it all the same, and the history goes on.

The folder that you opened cannot be deleted or renamed itself, and neither can what is on the drive a second time, because
a folder of a library is on beside the library.

A program hears when something cannot be deleted or moved, and `spoondrive log` has the reason. When the program has
finished by then, as it can on Windows, a notification tells you.

### Files that are not on SharePoint yet

[`spoondrive status`](#spoondrive-status) lists them, with the reason if SharePoint did not take one:

```
  NOT ON SHAREPOINT YET             SIZE  STATE
  Finance/Documents/Plans/May.docx  84 KB  Sora Lee has it open
```

It is tried again by itself, and at once with [`spoondrive send`](#spoondrive-send). `write off`, `off`, `logout` and
`reset` wait up to 20 seconds for such files and then stop, so that none is forgotten. With `--now` they go on, and move
the files to `~/spoondrive-unsent`, each under its path in the library. They are not sent from there. If a file cannot be
moved, for example because the disk is full, it stays in the list, and `spoondrive send` moves it later.

`not all of it could be saved on this computer` means that a program got an error while it wrote the file. SharePoint
keeps the version before, and the file goes out when you save it once more.

| Option | What it does |
|:---|:---|
| `--delete` | with `write on`: let programs also rename, move and delete there |
| `--now` | with `write off`: go on even if files are not on SharePoint yet |

## spoondrive send

```
$ spoondrive send
SharePoint has everything.
```

Sends what was saved now, without the few seconds of waiting, and also tries again what did not get through. It ends when
SharePoint has everything. Otherwise it names what is left, says why, and exits with 1. Use it in a script that has to be
sure, or before you close your laptop. If a program still has a file open that it has written to, `send` waits up to 15
seconds for it to close the file.

| Option | What it does |
|:---|:---|
| `--wait SECONDS` | wait at most so long. Without it, 10 minutes |

## spoondrive offline

```
$ spoondrive offline on Finance/Documents/Plans
Finance/Documents/Plans opens without a connection too, as soon as all of it is here.
214 files with 1.3 GB come in the background. What others change there comes too. spoondrive offline shows
how far it is.

$ spoondrive offline
  FOLDER                   STATE   FILES  HERE
  Finance/Documents/Plans  coming    214  412 MB of 1.3 GB

$ spoondrive offline off Finance/Documents/Plans
Finance/Documents/Plans is downloaded again when somebody opens it.
What was kept of it on this disk is deleted. Nothing on SharePoint was changed.
```

What you open stays on this disk anyway, until its [limit](#spoondrive-cache) is reached. `offline on` downloads all of a
folder before anybody opens it, with the folders below it, and keeps it for as long as you want. It does not count
towards that limit, and `cache clear` leaves it there. FOLDER is what [`write on`](#spoondrive-write) takes.

- **What others change comes by itself**, within about 10 minutes. Only what has changed is downloaded, and a folder that
  somebody renames or moves within its library stays here under its new name.
- **People go first.** It downloads with one request at a time, waits while a program reads something, and leaves half of
  [what Microsoft lets through](internals.md#reading) to you.
- **1 GB of the disk stays free.** If the rest is not enough, `offline` says how much is missing, and goes on once there is
  room.

| State | What it means |
|:---|:---|
| `counting` | the drive is finding out how much is in the folder |
| `coming` | files are being downloaded. HERE shows how much there is already |
| `here` | all of it is on this computer |
| `waiting` | SharePoint does not answer, the sign-in has ended, or this account may not see the folder. The line below says which. What is here opens all the same |
| `disk full` | there is not enough room |
| `not there` | somebody has deleted the folder, or moved it to another library, or you have no right to it any more |

`offline off` without a folder ends it for all of them. Signing out and `off` delete what was kept, too.

## spoondrive open

```
$ spoondrive open 'https://contoso.sharepoint.com/:w:/s/finance/EhT0c?e=abc'
Opened the folder of ~/SharePoint/Finance/Documents/Plan.docx
```

Opens the folder in the file manager. With a name, it opens the folder of that library. A path works too, also one as
[`spoondrive find`](#spoondrive-find) prints it, and `.` is the folder that you are in. For a file, the folder opens that
it is in, with the file picked if your file manager can do that. On WSL all of it opens in Windows Explorer.

**A link works as well:** the address of a page of SharePoint, of a document that is open in Word, Excel or PowerPoint for
the web, or what "Copy link" gives. The library has to be on. In a shell, a link belongs in quotes, because most have a
`&` in them. Without a screen, as over SSH, it prints the path that the link leads to.

## spoondrive extension

```
$ spoondrive extension

  A button in Chrome, Edge or Chromium opens what you see on SharePoint in the file manager. The browser gets it once:

  1  Open      chrome://extensions
  2  Turn on   Developer mode, which stays on
  3  Press     Load unpacked
  4  Choose    ~/.local/state/spoondrive/extension

  The path of that folder is on the clipboard. In the window that asks for it, press Home and then Ctrl+L.

  ✓ Google Chrome has the button.
```

Puts a button into Chrome, Edge and Chromium. With a press on it, the folder that the page shows opens in the file manager.
For a document it is the folder that the document is in. **Open in the folder** is in the menu of each link to SharePoint
too, in any page.

Without the developer mode the browser turns the button off. In a browser that is a Snap or a Flatpak the button does not
work.

The command waits until a browser has the button. Ctrl-C ends only the command, and the browser can get it later.

| What the button finds | What it offers |
|:---|:---|
| the library is not on | **Turn it on**, which opens the folder after that |
| a site with several libraries | the names of them, to choose one |
| you are signed out | **Sign in**, which opens the folder after that |
| the drive is stopped | nothing: it starts by itself |

The extension reads no page. It sees the address of a tab only when you press the button there, and that of a link only when
you choose **Open in the folder**. It gives them to spoondrive on this computer and to nobody else. A new version of
spoondrive brings its own version of the extension, and the browser takes that after the next press or at its next start.

`spoondrive extension off` takes it away. It leaves a browser when that starts the next time, and until then a press shows
that the file is not there. On WSL the browser is on Windows, and the button needs [spoondrive for Windows](install.md).

## spoondrive web

```
$ spoondrive web Finance/Documents/Plan.docx
Opened Finance/Documents/Plan.docx in the browser
```

Opens a file or a folder in the browser that you use. **Several people can write in a Word, Excel or PowerPoint file there
at the same time**, which programs on a computer cannot do through a folder. Other files, such as PDFs, pictures and text,
open in the viewer of SharePoint, and folders in their library. The path is one as [`spoondrive find`](#spoondrive-find)
prints it, or one on this computer. Without a path, it is the folder that you are in.

On Windows, Explorer has the same as **Open in browser** in the menu of a file or folder on the drive. In Windows 11 that
is under **Show more options**. `spoondrive down` takes it away, and `spoondrive up` brings it back.

| Option | What it does |
|:---|:---|
| `--print` | only print the address, for example to send it to somebody. They need access to the file as always |

On a computer without a screen it prints the address too.

## spoondrive find

```
$ spoondrive find budget 2026
   SIZE  CHANGED  STATE  FILE
  88 MB  Dec 19   part   Finance/Documents/2026 budget.xlsx
   2 MB  Nov 30   here   Finance/Documents/2026/Budget travel.xlsx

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

STATE says what is on this computer. Without anything there, a file is only on SharePoint, and if that is so for all of
them, the column is not there.

| State | What it means |
|:---|:---|
| `here` | all of it is on this computer, and it opens without a connection |
| `part` | a program has read a part of it, and only that is here |
| `waits`, `sending` | you have saved it, and it goes to SharePoint by itself |
| `not sent` | SharePoint does not take it. [`spoondrive status`](#files-that-are-not-on-sharepoint-yet) says why |

A script gets the rows on standard output. That there are more of them, or that a library is missing, is on standard
error: `50 of 120. More with -n 500`.

| Option | What it does |
|:---|:---|
| `--in PLACE` | only in this library or folder: a name, a path as `find` prints it, a path on this computer, or an address |
| `--type TYPES` | only these endings, such as `docx,pdf`. `folder` and `file` work too |
| `--newer TIME`, `--older TIME` | changed since then, or not since then: a day such as `2026-12-19` or `yesterday`, or `7d`, `2w`, `3m` and `1y` ago |
| `--larger SIZE`, `--smaller SIZE` | at least or at most so large, such as `10M` |
| `--sort ORDER` | `best`, `newest`, `oldest`, `largest`, `smallest` or `name`. It is `best` with words, and `newest` without |
| `-n COUNT`, `--offset COUNT` | show so many instead of the first 50, at most 5,000 at a time, and pass over so many |
| `--count-by WHAT` | count the files and add up their sizes, by `type`, `folder`, `month` or `year` |
| `--here` | list what is in one folder, as it is on SharePoint now: the one of `--in`, or the one that you are in |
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
`find` prints it, or one on this computer. In a folder of the drive its name is enough.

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
  Write      Finance/Documents/Plans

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
| `no access` | the library was deleted, or you have no right to it any more |
| `not there` | nothing is at the address of a single folder any more: somebody has renamed, moved or deleted it, or you have no right to it. Its new address [turns it on again](#working-in-one-folder-with-others) |
| `down` | the drive is down. `spoondrive up` brings the library back |

`Offline` is there if you [keep whole folders on this computer](#spoondrive-offline), and says how far they are.

`Write` names the folders that are [open for changes](#spoondrive-write), and says so if there are none. If something
that you saved there is not on SharePoint yet, [a third table](#files-that-are-not-on-sharepoint-yet) lists it, and
another one lists files that [somebody else changed too](#spoondrive-write), for 14 days or until one of the two versions
is gone. Yours is next to the other one.

The second table lists the files that are open or were read in the last minute. PARTS shows a file from its start to its
end: `█` was read, `▒` was read in part, and `░` was not read. BY names the programs that have it open. In a narrow
terminal, long names are shortened in the middle, and the less important columns are left out.

| Option | What it does |
|:---|:---|
| `--up` | for scripts: exit with 0 if the drive is up and answers, and with 1 if not |
| `--ready` | for scripts: exit with 0 if the drive is up and signed in, SharePoint answers, every library that `run` was given is on, and its folder for changes is open |

`--up` and `--ready` print nothing when all is well, and the reason when it is not.

## spoondrive up and down

`up` starts the drive. On Windows, and on Linux with systemd, the drive then also starts each time you log in to the
computer, and again after a crash. If it hangs, it is restarted after a minute; `up` does so at once, also without systemd.

`down` stops the drive, and it no longer starts by itself. If programs are using the folder, `down` names them and
changes nothing. Most often that is your own terminal, after a `cd` into the folder. Files that you saved are sent first,
for up to 5 seconds. If something is left, `down` says so, and it goes out when the drive is up again.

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
| `--write FOLDER` | let programs save in this folder and in no other, like [`spoondrive write on`](#spoondrive-write). Its library has to be on. The drive opens the folder again after a new sign-in, unless you closed it with `write off`. What else you open with `write on` counts until the next `run` or a new sign-in. An address from **Share** works too: nothing is open until the drive has found out where it leads |
| `--delete` | with `--write`: let programs also rename, move and delete there, like `spoondrive write on --delete`. If you take that away with `write on` or `write off`, it stays away after a restart too, until you type `write on --delete` |
| `--never-delete` | nobody can turn deleting on while this drive runs, not with `write on --delete` either |
| `--offline FOLDER` | keep this folder on this computer as a whole, like [`spoondrive offline on`](#spoondrive-offline). Its library has to be on. If the next `run` names another folder, or libraries and no folder, what was kept is deleted. A `run` without any names leaves it |
| `--owner UID[:GID]` | who can save, and whom the files belong to, as `1000` or `1000:100`. Without it, that is the user who runs the drive. For a container that runs as root. Linux only |
| `--others` | let every user of this computer read the folder. Unless you are root, `/etc/fuse.conf` has to contain the line `user_allow_other`. Linux only |

SharePoint extends a sign-in while it is in use. The drive keeps the extended one and goes on with it after a restart.
After `spoondrive logout` it only accepts a new one from the file.

## spoondrive folder

Prints the path of the folder. With a path, it moves the folder there: `spoondrive folder ~/Work`. The new place has to
be empty or not exist yet.

On Windows it prints the letter of the drive, and changes it: `spoondrive folder T:`. `spoondrive letter` is the same
command. The drive is `S:`, or another free letter if `S:` was taken the first time, and it keeps its letter from then on.

## spoondrive tray

On Windows, an icon in the corner of the taskbar says how the drive is doing:

| Icon | What it means |
|:---|:---|
| a folder | everything that you saved is on SharePoint |
| with an arrow | files are on their way, or a folder that is [kept here](#spoondrive-offline) comes |
| with a red mark | you are needed: you are signed out, SharePoint does not take a file, you cannot open a library any more, a folder that is kept here has no room, or deleting was stopped in the last day |
| pale | the drive does not answer, or there is no connection |

A press on it opens a small window with the files that wait and the folders that come. It has a button for what you can do,
such as **Sign in**, one that opens the folder, and one that turns the drive off. Windows 11 puts new icons behind the **^**
in the taskbar, and you can drag it out from there.

`spoondrive tray off` hides the icon, and `spoondrive tray on` brings it back. It comes with the
drive that Windows starts, and goes when you take that down.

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
| `spoondrive cache clear` | delete all copies. Nothing on SharePoint changes, and the drive still knows what programs that are open have read. What [`offline`](#spoondrive-offline) keeps stays |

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
spoondrive 0.18.0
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
