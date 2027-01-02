# Changelog

All notable changes are listed here. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and
versions follow [semantic versioning](https://semver.org/): a release that adds something raises the minor number, one that only
fixes raises the patch number. Each release's section here is its release notes.

## [0.18.2] - 2027-01-03

### Fixed

- If one program takes the drive down and another wants it at the same moment, as with `spoondrive up`, `on` or `write on`, the drive is up
  after that. Before, the second command said that it is up, and some seconds later it was down. This could happen for as long as the drive
  still sent what was changed last, which takes up to 5 seconds, and longer on a very busy computer.
- While somebody takes the drive down, `spoondrive status` says that it is stopping, and programs get `ending`. Before, it looked as if
  the drive was up.
- On a very busy computer, `spoondrive up` waits 30 seconds for the drive and not 15. Before, it could say that the drive does not answer
  just before it was up.
- On Linux with systemd, the drive also comes up again if the page of its last sign-in is still open when it goes down. Before,
  `spoondrive up` right after `spoondrive down`, or after an update, could say that the drive does not answer, and there was none.
- `spoondrive login` no longer says that your libraries are back while another program takes the drive down.
- On Windows, `spoondrive down` no longer fails while other programs keep all processors busy. Windows then needs from some seconds to more
  than 2 minutes to take the letter back, and `spoondrive down` waited for that and gave up.
- On Windows, `spoondrive down` works right after a file was saved. Before, it mostly said that programs still use the folder, because
  Windows says only a moment later that the file is closed.

## [0.18.1] - 2027-01-02

### Fixed

- If somebody else renames a folder in a kept folder and begins a new one with the same file names in its place, the files in both open
  without a connection. Before, those in the renamed one could be missing for up to an hour although the folder said `here`.
- If `spoondrive up` or `spoondrive folder` cannot go on because other programs use the folder, it offers both commands that are needed.
  Before, it offered `down --now` alone, and the drive was down after that.

## [0.18.0] - 2027-01-02

### Added

- `spoondrive extension` adds a button to Chrome, Edge and Chromium. It opens the folder that a page of SharePoint shows in the
  file manager, or picks the document in it. The menu of a link to SharePoint has the same in any page. If the library is not on,
  or you are signed out, the button does that first after a press.
- `spoondrive on --whole` turns on the library that a folder is in, when all you have is the address of that folder.
- Every command that takes a link reads those too that Outlook has changed to go through `safelinks.protection.outlook.com`.

### Changed

- What you save in a kept folder is fetched for the time without a connection 20 seconds after the last save, if it is smaller than
  10 MB and the library has fewer than 20,000 items. Before, each file waited two minutes.

### Fixed

- On Windows and WSL, `spoondrive open` and the notifications open a folder with a comma in its name. Before, Explorer could show
  another folder for one such as `2026,Q1`.
- `spoondrive logout` while the drive is down deletes the names of the files too that programs had open. Before, these stayed in the
  folder of the copies.
- On Linux, the notification about a file comes also if its name begins with a dash.
- `install.ps1` keeps the installer of WinFsp from being changed by another program while Windows asks for permission, as the setup
  file does.
- Without a connection, `spoondrive offline on` for a folder that has a kept one in it says what is still missing. Before, it
  said that all of it is here.
- What you save, rename or delete in a kept folder while the rest of it is still on its way stays like that without a connection.
  Before, the drive could show the folder as it was before that, until the connection was back. Nothing was lost on SharePoint.
- A kept folder that you rename, or a folder in it, opens under its new name also if the connection ends right after that. Before,
  that took up to 10 minutes.
- If the folder for the libraries has files in it, `spoondrive` says so before you sign in and choose, with the command that goes on.
- If `spoondrive up` or `spoondrive folder` cannot go on because this terminal is in the folder, it offers the same command once more.
  Before, it offered `down`.
- If somebody else renames a file in a kept folder and puts a new one in its place, both open without a connection. Before, the
  renamed one could be missing for up to an hour although the folder said `here`.

## [0.17.0] - 2027-01-02

### Added

- `spoondrive offline on FOLDER` keeps all of a folder on this computer, with the folders below it. It opens without a
  connection, and what others change there is downloaded before anybody opens it. That does not count towards the limit of the
  copies. `spoondrive offline` shows how far it is, and `offline off` ends it. Programs have `POST /api/offline` and the
  MCP tools `keep_offline` and `stop_offline`, a container has `run --offline FOLDER`, and the Helm chart has `offline`.
- On Windows, the menu of a folder in Explorer has **Always keep on this computer**, and **Stop keeping on this computer**
  once it is one of those. The window of the icon in the taskbar says how much of them is still on its way.
- `spoondrive find` shows which files are on this computer, and which ones are still on their way to SharePoint. In the
  answers for programs that is the `state` of a file.

### Fixed

- `spoondrive write off` with the whole path of a folder that is not open ends writing in no other folder any more. Before,
  it could be one whose path has these words in it.
- On WSL, a window of Explorer always goes along when somebody else moves the folder that it shows, or one above it. Before, it
  could stay at the old place, where nothing came any more.

## [0.16.0] - 2027-01-02

### Added

- `spoondrive open` takes a link: the address of a page of SharePoint, that of a document which is open in Word, Excel or
  PowerPoint for the web, or what "Copy link" gives. It opens the folder in the file manager, with the file picked. Programs
  get the same from `GET /api/path` and from the MCP tool `open_folder`.
- `spoondrive open` takes the path of a file too, and picks it in its folder. Before, it said that this is a file.
- On Windows, an icon in the taskbar says how the drive is doing: all is on SharePoint, files are on their way, you are
  needed, or there is no connection. A press on it opens a small window with the files that wait, why one of them was not
  taken, and buttons to sign in, to try again, to open the folder and to turn the drive off. `spoondrive tray off` hides it.

## [0.15.0] - 2027-01-02

### Added

- If somebody else renames the very folder that you opened with `write on`, or a folder above it, it stays open under
  its new name, and so does deleting. What you save goes there without anything that you have to do, also when the drive
  was down while the name changed. Before, all of it waited until you typed `write on` with the new name. In a container
  with `--write`, the old name in the command goes on meaning that folder. If somebody makes a new folder with the old
  name, both are open, and `write off` closes the one that you name. If folders trade their names, what waits in each goes
  along with its own.
- If somebody else moves that folder into another one, where other people may see it, what you save waits for you as
  before. Now the notification has a button for it: **Save there**. It is one notification, however many files or
  folders it is about. `spoondrive status` and `spoondrive write` say where the folder is now, and end with the command
  for it, which keeps deleting if you had allowed that. In a container, the new place after `--write` is enough, and what
  waited goes there.
- An editor that stays open while the drive starts again, as during an update, is known afterwards. If somebody else
  saved the file meanwhile, what the editor saves goes beside it and not over it. If somebody renamed the file or its
  folder meanwhile, it goes to the new name. Before, the drive forgot at each start what programs had read.

### Changed

- If something on the way stops only uploads for a while, as a proxy can, files go out sooner once the way is free.
  After 20 minutes it took up to 10 more until the last one was there, and now it takes 2 or 3.
- In a narrow terminal, `spoondrive status` shows the names of the files that wait, with the reason on a line below.
  Before, a long reason left no room for the names. If several files wait for the same reason, it is there once, and so
  it is in the answer of `spoondrive send`.
- `spoondrive ls` also lists the folders that you turned on by their address.
- `spoondrive status --ready` fails if a folder that you turned on by its address is not there any more.
- `spoondrive cache clear` while the drive is down keeps the notes on what programs have read. An editor that is still
  open then cannot save over the newer version of somebody else.

### Fixed

- After somebody had renamed a folder and given it its old name back, or had renamed it and then another one in it, a
  program that still had a file from there open could be told "not found" when it saved, or got a "(conflict …)" copy of
  its own version.
- A program made a new file in a folder that somebody else had renamed, and within two seconds another folder with a
  file of that name was given the old name. The next save of the program went over the file in there, which it had never
  seen. Now that file stays, and what was saved goes beside it. SharePoint has the older version in the version history
  of the file.
- If somebody moved the folder that you opened and made another one with the old name, what waited went into that one, and
  so did a new file that you saved a moment later. Now it waits for the folder that you saved it in.
- For up to half a minute after somebody had put another folder in the place of one in the folder that you opened, a program
  here could rename that one, or delete it if it was empty. Now the program is told that it is in use.
- If you turned on a single folder by its address and somebody renames that one, it is `not there` in `spoondrive status`,
  and `spoondrive doctor` says why. Before, it was `on` or `no access`, and the reason for files that wait was that the
  folder had been deleted, or that something had their name.
- `spoondrive open` and `spoondrive web` with the path that a folder had when you opened it say where it is now. They also
  find a folder that somebody has made in the last half minute.
- `spoondrive write on` with a folder that somebody had just made or moved could say for up to half a minute that there is
  no such folder, and a container with `--write` was not ready for up to a minute.
- If somebody changes only small and capital letters in the name of the folder that you opened, it stays open. Before,
  nothing could be saved there until you opened it again.

## [0.14.1] - 2026-12-30

A correction for taking the drive down on Linux, which every update does.

### Fixed

- On Linux, `spoondrive down` and an update took the folder off the system and then waited for good if a container or a
  service that started after the drive still had a copy of the folder, or if it was bound to a second place. The folder
  stayed empty, and `spoondrive up` said that the drive does not answer. Now the drive ends a second later, and the update
  goes on. Files that wait for SharePoint were not lost.
- An older drive that waits like this is ended by `spoondrive up` and `spoondrive down` of this version, after 15 seconds.
- If the folder is taken off with another tool while a container has such a copy, the drive ends as it does otherwise.
  `spoondrive status` went on saying that it is up.

## [0.14.0] - 2026-12-30

Working in one folder with others: programs and windows go along when somebody else moves things, notifications say who does
what, and the browser is one press away.

### Added

- If somebody else renames or moves a file or a folder that programs here work in, what they save goes to the new place, as
  the next version of the same file, also when another folder has the old name by then. Before, it made the old folder again,
  and there were two of the document. Windows of Explorer and file managers go along, and so do shells on Linux.
- If somebody else renames the very folder that you opened with `write on`, what you saved waits, also over a restart, and
  goes to the folder once you open it under its new name. A notification and `spoondrive status` say what that is. Before,
  it stayed on this computer for good.
- If somebody else deletes a folder in which a program works, it stays for that program until it is done. Word could not save
  there any more, and stopped at a window. The folder is on SharePoint again once a file is saved in it.
- Notifications say when somebody else has saved a document that you have open, and who, before you save yours. They also say
  when somebody else has moved or deleted what you work with, and when a file that waited for somebody is on SharePoint.
- `spoondrive web` opens a file or a folder in the browser, where several people can write in a document at the same time, or
  prints its address. Notifications have a button for it, the menu of Explorer has "Open in browser", agents have the
  tool `get_address`, and programs have the request `GET /api/address`.

### Changed

- The notification about a second version says who has saved the other one.
- The notification about several files that are not on SharePoint says why, if it is the same for all of them.

### Fixed

- If somebody else put a new file in the place of one that you had open, SharePoint answered to what you saved with an error
  that says nothing, and it was tried again for good. Now it goes beside the new file, as after any other conflict.
- A window of Explorer or a file manager that was opened a few seconds before somebody else changed something in the folder
  could go on showing the old list. It is now told of that as soon as the drive knows of the window.
- What a program wrote was lost if it had a document open while another program on this computer saved that twice, and
  somebody else had saved it as well. Now it is in a version of its own.
- If a program gave a file the name of a backup and wrote to it, and you turned saving off for the folder within a minute,
  what it wrote could be lost. Now it is always with the rest that was not on SharePoint yet.

## [0.13.1] - 2026-12-30

Corrections for files that a program saves, renames or deletes while others change them, and quicker first walks and news in
large libraries.

### Changed

- Two drives of the same person, such as one on Windows and one in WSL, share the requests that Microsoft allows. Both sent
  as many as one alone may, so that when both were busy, SharePoint asked them for one pause after another. Now a drive
  sends half as many after such a pause, and slowly more again.
- A pause that SharePoint asks for goes on when spoondrive starts again.
- The first walk through a large library, as with `ls -R`, `du` or a search in Explorer, takes about half as long. A folder
  comes from the index of names as soon as its own files are known, and not only once all files of the library are.
- While many files go out, as when a file manager copies a large folder into the drive, what a program waits for goes first.
  In a simulation with 2,500 files, opening another file took 0.45 seconds in place of 1.7, and renaming one 0.6 in place
  of 1.3. No more requests go out than before.
- With more than 8 folders in view, as in an editor that listens to a whole project, changes of other people arrive sooner in
  libraries of up to 10,000 files and folders. In a simulation with 100 folders it was 14 seconds in place of more than 3
  minutes, and up to a minute and a half while others always work in the library. spoondrive asks for the names of
  everything in one or two requests, and lists only the folders in which something is new.

### Fixed

- If somebody else saved a file at the moment at which spoondrive read the index of names, a program here that went on to
  save the same file could write over that version without a copy of its own beside it. An ETag is now only taken over
  with the size, the time and the revision that belong to it.
- A file that was saved here, sent, and then renamed within 10 minutes went out once more after the next start. If somebody
  else had deleted it meanwhile, it came back, and if they had changed it, there was a copy beside it for nothing.
  `spoondrive down` said that such files are not on SharePoint yet.
- If a program renamed a file, as to `Plan.txt~`, and saved a new one, and somebody then took the old one back over that,
  SharePoint kept the new one. After 10 minutes the drive showed that too. Now the old one goes out again.
- A new file that got another name at the very moment its upload ended could have its old name again later.
- A file that a program deleted came back after 20 seconds if that program went on writing new files, as one that keeps the
  last few reports or backups does. The same happened when many files waited to go out.
- If a program renamed a file as a backup, as to `Plan.txt.bak`, changed it, and gave it its old name again within a few
  minutes, the change ended up beside the file, and a notification said that somebody else had changed it. It is now the
  next version of the file.
- If a program deleted a file while another one had it open, saved in it and closed it, and SharePoint then refused the
  deletion, what had been saved was gone. It now stays with the file.
- If the upload of a new file of more than 64 MB broke off right after a program had deleted the file that it was a copy of,
  that one went into the recycle bin, and SharePoint had only an empty file. Now it stays until the copy is there.
- If a program had a file open since before its ETag changed on SharePoint, and another one gave it the name of a backup, what
  the first one saved after that was gone. It now goes into the backup, or into a copy beside it if somebody else has saved
  the file since.
- While a file manager copied a folder of 40 files or more into the drive, it could not delete another file: after 20
  seconds that was "in use". Now the file is gone from the folder after 3 seconds at most, and goes from SharePoint once
  the copies are there. One that another program has open and can write to is still "in use".
- If a program saved a few files all the time, faster than the connection could send them, other files did not go out
  until it stopped. Now what waits longest goes first.
- If something on the way to SharePoint stops uploads and lets everything else through, as some proxies do, a notification
  now says so after a quarter of an hour. Before, only `spoondrive status` had it, and the file went out several times a
  minute for nothing.
- If a program saved a new file and deleted an old one right before `spoondrive down`, the old one was there again after the
  next `up`. `down` and `send` now wait for that too.
- If an error in spoondrive itself left a part of it locked, the drive hung for good, and nothing started it again. It now
  ends after 50 seconds, and systemd, Windows or the container starts it again. The log names such an error.
- If a program kept a new file open for more than a minute, wrote the rest of it and closed it, and the drive went down
  right after that, a copy with only the first part of it, such as `notes (recovered PC …).txt`, came to SharePoint after
  the next start.
- A file that was saved here and then got a name of eight digits, as with `mv notes.txt 12345678`, had its old name again
  after 10 minutes.
- `spoondrive status` and `spoondrive send` say in a few words why a file waits. Without a network, the address and the error
  of the system followed in the same line.
- Without a network, `spoondrive send` waited for its full 10 minutes if there was a file in a new folder. It now ends
  as soon as nothing more can go out.
- After the clock of a computer that was ahead was set back, the drive listed folders one by one until the clock had caught
  up.
- The limit of the copies now counts the room that they take on the disk. Thousands of small ones took more than it said.
- Files that programs had left behind, such as a download that broke off, stayed on the disk for good when somebody deleted
  their folder elsewhere. They now go after a week.
- No sign-in window opens for the index after the program that needed it has ended.

## [0.13.0] - 2026-12-29

A setup file for Windows: download it, open it with a double-click, and sign in.

### Added

- `spoondrive-0.13.0-windows-setup.exe` installs spoondrive on Windows without PowerShell. It carries the programs for
  x64 and arm64 and the driver WinFsp, needs no network until the sign-in, and goes on with the first steps in the same
  window. For a program that is there already, it is the update: if a file is open in the drive, it names the program that
  has it open, and waits until you have closed it.
- The setup file has `--quiet` and `--folder`, for scripts.

### Changed

- On Windows, the line for PowerShell updates spoondrive in the folder where it is, also when that is not the usual one.
  Before, it put a second one into the usual folder unless `SPOONDRIVE_BIN_DIR` was set again. With another folder in
  that variable, it now says where spoondrive is installed, and changes nothing.

### Fixed

- On Windows, an update that was interrupted while it copied the new program could leave none at all. Now the new files
  are complete before the drive stops, and then only their names change.
- On Windows, spoondrive could not be removed after `spoondrive reset`, or when nobody had signed in yet.

## [0.12.0] - 2026-12-29

On Windows, the sign-in is encrypted on the disk, and the window for signing in on another computer stays until you close
it.

### Changed

- On Windows, spoondrive encrypts the sign-in that it keeps with the key of your Windows account. A copy of the file is of
  no use to another account or on another computer. The update encrypts the one that is there, and you stay signed in. If
  you go back to 0.11, you have to sign in again.
- The scripts that sign in for a server no longer close the window by themselves. The window says that you are signed in,
  that the code is copied, and that you can close it.
- `spoondrive login --stdin` goes on as soon as the line with the sign-in is there, and does not wait for the end of the
  pipe.

### Fixed

- When a file cannot be deleted, moved or renamed because it is open elsewhere, the notification and the log say who has it
  open, as they do for saving. If that was you, in another window, they said "somebody else".
- On Windows, a request at the moment in which the sign-in was renewed could find the file of the sign-in busy, and take it
  for signed out. It reads the file again now. The same goes for the other files that spoondrive keeps.

## [0.11.0] - 2026-12-29

The list of libraries is there in seconds, the status says more, and saved files are safer when the network or the computer
fails.

### Added

- `spoondrive status` lists files that somebody else changed at the same time, until one of the two versions is gone.
  Before, only a notification and the log had them. It also says when no folder is open for changes.
- A library that was deleted, or that you have no right to any more, has the state `no access`. `spoondrive doctor` and
  all commands that look into it name it.
- In a folder of the drive, commands take names from there: `spoondrive read May.txt`, `spoondrive find --in Plans` and
  `spoondrive write on Plans`. `spoondrive find --here` lists that folder, and `spoondrive open .` opens it. Elsewhere,
  `spoondrive open` takes the path of a folder as `find` prints it.
- `spoondrive find --newer yesterday`, and `today`.
- `spoondrive log` says why a program could not save: which folder is not open for changes, which program tried it, and
  the command that opens the folder.
- `spoondrive on` says when a folder is also in a library that is on.

### Changed

- `spoondrive on` and `ls` ask SharePoint a few requests for the list of libraries instead of hundreds. In a large
  company that takes about 5 seconds instead of 15, and libraries of sites inside other sites are in it.
- That list, and what a word finds in it, begins with the libraries where you or your colleagues have worked lately.
- `spoondrive ls` no longer counts what is in a library, because that took a request for each. `--json` and the API have
  `edited`, when you changed something there last, in the place of `items`.
- `spoondrive login contosoo` says at once that there is no such SharePoint, instead of opening a page that leads nowhere,
  and so does `spoondrive on` with a wrong address.
- A sign-in that was pasted without its address is no longer refused. spoondrive asks for the address.
- `spoondrive login` without an address signs in to the server that needs it.
- Notifications about files of one kind no longer hold back those of another for 10 minutes.
- When a folder is not found, the command to try is one that finds it, or that turns its library on.
- After deleting has stopped because of too many files, `spoondrive status` names the folder in the command to go on.
- Large files come faster from a server that is far away: with an answer after 300 ms, 1 GB takes 12 seconds instead of 15.
- Copying thousands of files into a folder takes a third less of the processor.
- When one program has used up the requests that SharePoint allows, a file that you open meanwhile comes earlier, after
  1.3 seconds instead of 2.1.
- Writing over a large file while its last version is being sent no longer copies it first.
- `spoondrive find`, `search`, `read` and `send` say within half a minute that the drive does not answer, if it hangs.
- The first start asks for a missing `fuse3` before it shows the steps.
- When SharePoint asks for a pause, commands say so and when it ends, instead of that it does not answer.

### Fixed

- A saved file that was not on SharePoint yet could be lost if a program wrote over it and the drive was killed in the
  middle. The version before now stays until the program is done or SharePoint has the next one, also when a shell writes
  it with `>`.
- If a program began to write over a file in the moment in which its last version was about to be sent, half of the new
  version went to SharePoint, and the last one never did.
- After a program had read more than a thousand files, the next file could take 25 seconds to open while folders were
  listed. Now it takes about one second.
- A new file that was deleted or renamed right after the network had failed could come back under its old name, if
  SharePoint had received it after all.
- If something between this computer and SharePoint, such as a proxy, answered an upload with a page of its own, the file
  could count as sent. It could also make a folder look empty.
- A library that was deleted on SharePoint looked like an empty folder. Programs get an error now.
- The first program on Linux that opened a file right after somebody else had saved it could get "Stale file handle". It gets
  the new version now.
- With `spoondrive renew off`, a program that read a file after the sign-in had ended waited for 2 minutes for its error.
- One damaged file in the folder of waiting changes kept all others in that library from being sent, or the library from
  being opened for changes.
- spoondrive waits an hour at most when SharePoint asks for a pause.

## [0.10.1] - 2026-12-29

`spoondrive send` right after a save on Windows no longer gives up.

### Fixed

- `spoondrive send` could say "a program still has it open" about a file that a program had just saved and closed, mostly on
  Windows, which can take a moment to close it. The file went out by itself some seconds later, but a script stopped there.
  `send`, `send_changes` for agents and `POST /api/send` now wait up to 15 seconds for such a file. So do `write off`, `off`,
  `logout` and `reset`.

## [0.10.0] - 2026-12-29

The file managers of Linux show by themselves what others change, and you hear who has a document open.

### Added

- A folder that is open in a file manager of Linux, such as Files, Dolphin or Thunar, changes when somebody else adds,
  saves, renames or deletes something in it. So does one that Explorer has open under `\\wsl.localhost`. As with the drive
  letter, it mostly takes 10 to 20 seconds.
- Other programs that listen to a folder with inotify hear of these changes too, such as `inotifywait` and editors.
- If you open a document in Office or LibreOffice that somebody else has open on SharePoint, a notification says who. This
  works in folders that you opened with `write on`.

### Changed

- For a file that waits because somebody has it open, `spoondrive status` and the notification say who that is, or that
  you have it open somewhere else yourself. The notification comes after 2 minutes instead of 10 when it is somebody
  else.
- After the computer has slept, the drive goes on at once. Before, saved files could wait for up to some minutes, and the
  first folder until the old connections had failed.

### Fixed

- A file that somebody else had just made was not found when a program opened it by its path, until the folder had been
  listed again. If its list of the folder is older than 30 seconds, the drive now asks SharePoint before it says that
  there is no such file.
- If the drive ran as root and crashed while a program that it had started was still there, such as a notification, the
  folder hung, and with it every program that looked into it, until that one had ended.
- If a program went through thousands of folders just when the drive asked SharePoint about another one, or right after you
  had saved something there, the drive could forget what that folder had looked like before. If somebody else saved a file
  in it then, a program that wrote a file of that name without reading it first could replace that version. It now keeps
  both, as always.

## [0.9.0] - 2026-12-29

Explorer shows by itself what others change on SharePoint.

### Added

- A folder that is open in Explorer changes when somebody else adds, saves, renames or deletes something in it, mostly
  within 10 to 20 seconds. Nobody needs to press F5. Libraries that you turn on or off come and go there by themselves
  too.

### Changed

- Programs that Windows and Linux cannot tell of a change, such as `ls`, `dir` and the file managers of Linux, get the
  newest list of a folder. Before, they got one that could be 10 minutes old, and the new one the next time.

### Fixed

- A program could delete the new version of a file that somebody else had just saved, although no program here had
  shown that version yet. The deletion is refused now, until one has. This is so for new files too, after a restart, and
  after the file or its folder has got another name.
- A program that writes to a file without reading it, as an export does, could write over the new version of somebody
  else that nobody here had seen yet. What it writes goes beside the file now, as a conflict copy.
- An editor makes a backup by giving a file another name, such as `Plan.old`. If another program read the backup in the
  minute after that, and somebody else saved the file at that moment, that program could write over the other version
  without a copy of its own. Both are kept now.
- A program had an old version of a file on the screen, and somebody else and then another program here had saved the file
  since. If SharePoint changed something about the file in the moment before the first program saved, that program wrote
  over the others. What it saves is beside the file now, as a conflict copy.
- A program saved by way of a temporary file, and another program had left one with the same name. If that other program had
  read a newer version of the file, or had just saved the file itself, that version was written over, although the program
  that saved last had never read it. What it saves goes beside the file now, as a conflict copy.
- A program had a file open, somebody else saved the file, and then its folder got another name. What the program saved
  after that brought the old folder back, with this one file in it. It is beside the file now, as a conflict copy.

## [0.8.0] - 2026-12-28

Programs can delete, move and rename, in the folders where you turn that on.

### Added

- `spoondrive write on --delete FOLDER` lets programs also delete, move and rename what is on SharePoint, in this folder
  and below it. Folders that are open already stay as they are: programs can save there and nothing more.
- What is deleted goes to the recycle bin of SharePoint, for 93 days, and only in the version that you saw. A file that
  somebody has open or has just saved stays. A folder goes only when it is empty.
- A file or folder that is moved or renamed keeps its history, its links and its permissions.
- After 100 files and folders in 10 minutes, in all libraries together, deleting turns itself off, until you turn it on
  again.
- A notification says when something was not deleted or moved after all, and the program does not hear of it any more.
- `spoondrive run --delete` for containers, and `run --never-delete`, with which nobody can turn deleting on. The Helm
  chart always sets that. `delete` in the JSON of `write` and of the status, and in `/api/write`.

### Changed

- In a folder where deleting is on, programs that save by deleting the old file, or by renaming it to `Plan.bak` first,
  make a new version of it. Elsewhere they still get "permission denied".

## [0.7.1] - 2026-12-28

Large files arrive in deep folders too.

### Fixed

- SharePoint refused files of more than 64 MB when their path there was longer than about 250 characters. The file stayed
  on this computer and waited, and a new one stood on SharePoint empty. Such files go out now, also those that still wait
  from before.

### Changed

- The packages, the image and the Helm chart say in their descriptions that programs save files too.

## [0.7.0] - 2026-12-28

Programs can save files, in the folders that you open for it and in no other. Nothing that was saved gets lost on the way
to SharePoint.

### Added

- `spoondrive write on FOLDER` lets programs save in a folder: new files, new versions of those that are there, and new
  folders. `write off` closes it, and `write` lists what is open. Everything else stays for reading only, as before.
- A saved file is on this disk before the program goes on, and goes out in the background within seconds. It waits there
  over a crash, a restart, an expired sign-in and days without a network.
- If somebody else changed a file since you opened it, both versions stay. Yours gets a name with "conflict" in it. The
  drive looks into the file first, so a lost connection, or SharePoint writing into a document by itself, makes no second
  file.
- What is on SharePoint is never renamed or deleted. Programs that save by swapping files, such as Word, get what they
  need without it, and make one new version.
- `spoondrive` lists what is not on SharePoint yet, and why. `spoondrive send` sends it now and waits. A notification says
  when SharePoint does not take a file, or when somebody else changed it too.
- `off`, `logout`, `reset` and `write off` stop when something would stay behind. With `--now` they go on, and the files
  are put into a folder of their own on this computer.
- `spoondrive run --write FOLDER` and `--owner USER` for containers, `SPOONDRIVE_OWNER` for Compose, and `write` and
  `owner` in the Helm chart.
- Agents and programs can open and close folders for changes, and send what waits: `open_for_changes`,
  `close_for_changes` and `send_changes` in MCP, `/api/write` and `/api/send` over HTTP.

### Changed

- The first steps are easier to follow. A line shows how far you are, the numbers that you can type stand out, and
  examples show how to choose one library, several, or all from one to another. What is on has a mark, and the end lists
  the commands for every day. `reset` and the install scripts look the same way.
- Numbers can also be typed as `1 - 3` or `1~3`. If one of them is not in the list, it says which, and nothing is turned
  on. Before, `9` in a list of 7 could turn on a library with a 9 in its name.
- After the address of a site with several libraries, you choose among them by number.
- `spoondrive run` with names of libraries closes all folders that `--write` does not name.

### Fixed

- On Windows, when another drive had `S:`, the first steps still spoke of `S:` after they had taken another letter.
- On Windows, a file could open in the version from up to ten minutes ago after somebody else had saved it. It is now at
  most 30 seconds old, as on Linux.

## [0.6.1] - 2026-12-28

Better answers from `spoondrive read`: long documents are read whole, `--about` keeps to the question, and without a
network nobody waits for two minutes.

### Fixed

- PDFs with thousands of pages were cut when all pages share one list of pictures, or when each page brings its own
  fonts. Word documents were cut at some old drawings.
- When a part of a document is missing in the text, a line at the end says so, and `cut` in JSON. It was not said of
  some damaged PDFs.
- `spoondrive read --about` and the tool `read_file` left out nothing that had a word such as "and" in it. They print
  only what is about the question.
- Without a network, `spoondrive read` and `read_file` say so after a few seconds, and when you are signed out after 20.
  They waited for two minutes.
- `spoondrive find`, `search` and `read` say what helps next: to sign in when nobody is, or to look for the file by its
  name when it is not at the path. `find` says that nothing fits also when the names are old.
- After an update, `find`, `search` and `read` say that the drive of the version before still runs, and that
  `spoondrive up` changes that. They said that there is no such command.
- `spoondrive read -n` says how much more there is, and the notes of `read` are no longer JSON in a terminal.

## [0.6.0] - 2026-12-28

Find, search and read files in large libraries, from the terminal and for agents, with a few requests instead of
thousands.

### Added

- `spoondrive find` finds files by name, type, age and size in all libraries, and counts them by type, folder, month or
  year. The names of a library come with one request, stay on this disk, and are asked for again only after a change.
- `spoondrive search` finds files by what is in them, also in PDFs, with the search of SharePoint. Nothing is
  downloaded.
- `spoondrive read` prints the text of Word, Excel, PowerPoint and PDF files, and of all that is text already. It
  downloads only the parts with text in them, and with `--about` it prints only the passages about something.
- The same for programs: the tools `find_files`, `list_folder`, `count_files`, `search_text` and `read_file`, and
  `GET /api/files`, `/api/folder`, `/api/count`, `/api/search` and `/api/text`.
- spoondrive sends no more than 2,400 requests in 5 minutes to a server. Microsoft takes 3,000 from one person, and
  slows down or blocks whoever sends more. `spoondrive status --json` says how many there were, also before a restart.
- Without a network, folders that you never opened show what is in them, if `find` was used in the library before.

### Changed

- A long file that is read from start to end takes a quarter of the requests, and came 2.5 times as fast in our tests.
- When the copies reach their limit, those that were read only once are deleted first. A program that goes through a
  whole library no longer pushes out what you open every day.

## [0.5.2] - 2026-12-27

The sign-in window stays open until you close it, and says what comes next. There is no 0.5.1: its release was stopped
for the last of the fixes below.

### Changed

- After the sign-in, the window no longer closes by itself. It shows who is signed in and what comes next, and says that
  you can close it. The terminal and the programs that waited go on at once. If you leave it open, it closes when
  spoondrive needs its browser again, for the next sign-in or for `spoondrive logout`.
- That page looks better, in light and in dark, and has an address that reads well.

### Fixed

- Explorer no longer shows the drive as full, with a red bar and "0 bytes free".
- On Windows, `spoondrive logout` and `spoondrive reset` wait until the browser has let go of its files, and no longer
  fail right after a sign-in.
- The Windows installer also stops in the window of an administrator where PowerShell cannot compile the check for it.
- On WSL, a sign-in waits until the browser of the one before has ended, which can take a busy computer 20 seconds. It
  failed then.

## [0.5.0] - 2026-12-27

SharePoint on a drive letter: spoondrive runs on Windows, with the same sign-in, and with files of any size.

### Added

- spoondrive for Windows 10 and 11, on x64 and arm64. One line in PowerShell installs it, and the libraries are on `S:`,
  or on the letter that you choose with `spoondrive folder T:`. Windows asks once, for WinFsp, the driver that gives the
  drive its letter.
- Files have no limit of size there. Only what a program reads is downloaded, as on Linux.
- The drive starts when you sign in to Windows, without a window, and comes back after a crash and when it hangs.
- It goes through the proxy that is in the settings of Windows, also one that comes from a script of your company.
- "Installed apps" removes it, with the sign-in, the settings and the copies.
- `spoondrive completion powershell`: Tab completes commands and the names of libraries.

### Changed

- The lists of the folders that you saw stay on the disk, on Linux as well. They open at once after a restart, and also
  without a network.
- Whoever signs in with another account starts without the copies and the folders of the one before.

## [0.4.0] - 2026-12-27

A sign-in that ends no longer stops your work, and the terminal looks like spoondrive.

### Added

- When a sign-in ends while a program reads, spoondrive renews it. It signs in again without a window as long as Microsoft
  remembers you, and otherwise shows a notification with a button that opens the sign-in window. The program waits
  meanwhile, and reads on. On WSL the notification is one of Windows.
- `spoondrive renew` chooses between that (`auto`), always asking first (`ask`), and doing nothing (`off`). Programs have
  it as the tool `set_renewal` and as `PUT /api/renew`, and the status says which it is.
- `spoondrive` and `spoondrive help` begin with the logo in a terminal that has room for it. What you can type stands out
  in copper there and in every message.
- The manual page has examples, and sets commands and their words apart.
- The sign-in window says that you are signed in before it closes.

### Changed

- Signing in again takes seconds: your address is filled in, and the libraries that were on come back without a new
  search for all others.
- To programs of Windows, the folder on WSL says "A retry should be performed" when the sign-in has ended or SharePoint
  does not answer. Windows made "A device attached to the system is not functioning" out of it before.
- `spoondrive status` shows who was signed in also when the sign-in has ended.

### Fixed

- A message that begins with a long path no longer begins with a row of `x`.
- `spoondrive help` stays readable in a narrow terminal: what a command does stands below it there.
- The name and the address of somebody who may not open the first site of the server come from a library that is on.
- A folder is no longer called closed when somebody signs in again at the moment in which it is opened.

## [0.3.1] - 2026-12-27

Word, Excel and PowerPoint on Windows open documents from the folder on WSL.

### Fixed

- On WSL, Word, Excel and PowerPoint could not open a document from the folder. They ask for the right to change it first,
  and gave up at the answer that the whole disk is read-only. Now they hear that this file may not be changed, and open
  it for reading. Programs on WSL show "Permission denied" instead of "Read-only file system" when they try to write.
- In a container with the network of the host, the log names the container in the command that sets it up, and not the
  host.
- A path that is too long for the line of the terminal gets a line of its own when a library is turned on.

## [0.3.0] - 2026-12-27

From the installation to the first file in one go, and one command to start over.

### Added

- `spoondrive` alone sets everything up the first time: it signs you in, lists your libraries, and turns on the ones that
  you choose by number, by a part of the name or by an address. With more than 20 libraries it begins with the 10 that
  changed last. If you stop in between, the next `spoondrive` goes on from there.
- The install script goes on with that by itself. `SPOONDRIVE_SETUP=no` ends it after the installation.
- If the package `fuse3` is missing, spoondrive offers to install it before you sign in.
- When a sign-in expired, `spoondrive` offers to sign in again.
- `spoondrive reset` takes everything back to how it was after the installation. It asks first. Agents have it as the tool
  `reset`.
- `spoondrive on` without a name lists the libraries to choose from.
- A container says in its log how to set it up.

### Changed

- `spoondrive login` goes on with the choice of libraries when none is on yet.
- On a server, the sign-in shows the lines to run on another computer first. The way with nothing but a browser comes
  after `?`.
- With Compose, the commands print the paths of the host and not those of the container.
- If the shell does not look in `~/.local/bin`, the install script prints a line that changes that for good, for bash, zsh
  and fish.

### Fixed

- `spoondrive logout` no longer refuses for good after the browser profile could be deleted only in part, as when the
  browser still had a file open.
- `spoondrive down` takes off what a drive that was killed left behind also when the settings are damaged.
- [Containers and Kubernetes](https://github.com/kanggu12/spoondrive/blob/v0.3.0/docs/containers.md#on-wsl-and-without-systemd)
  has what Docker on WSL needs before it can show the folder.

## [0.2.0] - 2026-12-27

Agents, editors and scripts can now do everything that you do with the commands.

### Added

- `spoondrive mcp`, a server for the [Model Context Protocol](https://modelcontextprotocol.io) with 14 tools: the status, the
  libraries, turning them on and off, signing in through a window of your browser, the drive, the copies, the log and the check for
  problems. `--read-only` offers only the tools that change nothing.
  [Agents and editors](https://github.com/kanggu12/spoondrive/blob/v0.2.0/docs/mcp.md) shows how to connect a client.
- `--json` for every command that has an answer. Errors are JSON then too, with what is wrong and what helps.
- HTTP on the Unix socket of the drive, with the same answers:
  [Scripts and programs](https://github.com/kanggu12/spoondrive/blob/v0.2.0/docs/api.md). The status now says where the socket is.
- `spoondrive log -n COUNT` prints as many lines as you want.

### Changed

- With `--json`, errors go to standard error as JSON and no longer as text. Times are in UTC and whole seconds.

### Fixed

- `spoondrive cache size NaN` was taken for a size, and deleted the copies.
- When a library is on a server that nobody is signed in to, the command that the error names now signs in to that server.

## [0.1.1] - 2026-12-27

A fix for slow reading of many small files, and new guides.

### Added

- A guide for [troubleshooting](https://github.com/kanggu12/spoondrive/blob/v0.1.1/docs/troubleshooting.md): what each
  message means and what to do.
- Figures of how the drive runs in Docker and Kubernetes and of the sign-in on a server without a screen, and
  measurements of the speed.

### Changed

- All guides are rewritten: shorter sentences, plainer words, and tables for the options of each command.

### Fixed

- A program that read many small files, such as `grep -r`, could become slow after another one had stopped in the middle
  of a folder. Files were then fetched one at a time. With 150 ms for each answer, a folder with 100 small files took 15
  seconds, and now takes 3.
- A folder for which the server gives no date was shown with the year 1. It now has the time at which the drive started.

## [0.1.0] - 2026-12-27

The first version: SharePoint as a folder on Linux, for reading, signed in through your browser.

### Added

- `spoondrive login` signs in with a window of your default browser: Chrome, Edge, Chromium, Brave or Vivaldi, on WSL that of
  Windows. No app has to be registered. On a server without a screen it takes the sign-in from another computer: a line for
  Windows, macOS or Linux opens a window there and leaves a code to paste, and `spoondrive login --print` sends it over SSH.
- `spoondrive ls` finds the libraries of all sites, and `spoondrive on` and `off` show them in `~/SharePoint` and take them out.
  `on` also takes addresses from the browser and sharing links.
- Files are read in pieces as programs ask for them, and copies stay on the disk up to a limit (`spoondrive cache`).
- Programs that go through many small files, such as `grep -r` and `cp -r`, have the next ones ready when they get there.
- The folder stays when the network drops or the sign-in runs out, and programs read on after it. With systemd, a drive that crashes or
  hangs is restarted.
- `spoondrive status` shows what is being read and by which program, `spoondrive log` what happened, and `spoondrive doctor` what is
  missing on this computer. `ls`, `status` and `doctor` print JSON.
- `spoondrive run` keeps the drive up in the foreground, with a sign-in from a file and the libraries that it is given.
- A container image for x64 and arm64, a Compose file, and a Helm chart that shows the libraries to the pods of a cluster.
- Packages for Debian, Fedora, openSUSE, Alpine and Arch, an install script, a manual page, and completions for bash, zsh and fish.

[0.18.2]: https://github.com/kanggu12/spoondrive/compare/v0.18.1...v0.18.2
[0.18.1]: https://github.com/kanggu12/spoondrive/compare/v0.18.0...v0.18.1
[0.18.0]: https://github.com/kanggu12/spoondrive/compare/v0.17.0...v0.18.0
[0.17.0]: https://github.com/kanggu12/spoondrive/compare/v0.16.0...v0.17.0
[0.16.0]: https://github.com/kanggu12/spoondrive/compare/v0.15.0...v0.16.0
[0.15.0]: https://github.com/kanggu12/spoondrive/compare/v0.14.1...v0.15.0
[0.14.1]: https://github.com/kanggu12/spoondrive/compare/v0.14.0...v0.14.1
[0.14.0]: https://github.com/kanggu12/spoondrive/compare/v0.13.1...v0.14.0
[0.13.1]: https://github.com/kanggu12/spoondrive/compare/v0.13.0...v0.13.1
[0.13.0]: https://github.com/kanggu12/spoondrive/compare/v0.12.0...v0.13.0
[0.12.0]: https://github.com/kanggu12/spoondrive/compare/v0.11.0...v0.12.0
[0.11.0]: https://github.com/kanggu12/spoondrive/compare/v0.10.1...v0.11.0
[0.10.1]: https://github.com/kanggu12/spoondrive/compare/v0.10.0...v0.10.1
[0.10.0]: https://github.com/kanggu12/spoondrive/compare/v0.9.0...v0.10.0
[0.9.0]: https://github.com/kanggu12/spoondrive/compare/v0.8.0...v0.9.0
[0.8.0]: https://github.com/kanggu12/spoondrive/compare/v0.7.1...v0.8.0
[0.7.1]: https://github.com/kanggu12/spoondrive/compare/v0.7.0...v0.7.1
[0.7.0]: https://github.com/kanggu12/spoondrive/compare/v0.6.1...v0.7.0
[0.6.1]: https://github.com/kanggu12/spoondrive/compare/v0.6.0...v0.6.1
[0.6.0]: https://github.com/kanggu12/spoondrive/compare/v0.5.2...v0.6.0
[0.5.2]: https://github.com/kanggu12/spoondrive/compare/v0.5.0...v0.5.2
[0.5.0]: https://github.com/kanggu12/spoondrive/compare/v0.4.0...v0.5.0
[0.4.0]: https://github.com/kanggu12/spoondrive/compare/v0.3.1...v0.4.0
[0.3.1]: https://github.com/kanggu12/spoondrive/compare/v0.3.0...v0.3.1
[0.3.0]: https://github.com/kanggu12/spoondrive/compare/v0.2.0...v0.3.0
[0.2.0]: https://github.com/kanggu12/spoondrive/compare/v0.1.1...v0.2.0
[0.1.1]: https://github.com/kanggu12/spoondrive/compare/v0.1.0...v0.1.1
[0.1.0]: https://github.com/kanggu12/spoondrive/releases/tag/v0.1.0
