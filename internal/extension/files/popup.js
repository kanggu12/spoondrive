"use strict";

// version is that of this file, as in worker.js.
const version = "0.0.0";

const one = (what) => document.querySelector(what);

// show puts an answer into the window. Everything in it is text, because names and links come from other people.
function show({ title, text = "", command = "", buttons = [] }, works = false) {
  document.body.classList.toggle("works", works);
  one("h1").textContent = title;
  one("p").textContent = text;
  one("code").textContent = command;
  one("code").hidden = !command;
  one("nav").replaceChildren(...buttons.map(({ label, does }, n) => {
    const key = document.createElement("button");
    key.textContent = label;
    key.classList.toggle("first", n === 0);
    key.addEventListener("click", does);
    return key;
  }));
  one("nav").hidden = buttons.length === 0;
  // Enter presses it, and the line around it is for whoever goes through the window with the keyboard.
  one("button")?.focus({ focusVisible: false });
}

// copies is a button that puts a command on the clipboard.
const copies = (command) => ({
  label: "Copy the command",
  does: async (press) => {
    await navigator.clipboard.writeText(command);
    press.target.textContent = "Copied";
  },
});

const doing = { open: "Opening", on: "Turning it on", login: "Waiting for the sign-in" };

// ask has the program on this computer do something, and shows what came of it.
async function ask(wish) {
  show({ title: doing[wish.do], text: wish.do === "login" ? "It goes on in the window for it." : "" }, true);
  // The worker can end meanwhile, as when the extension is loaded anew. The program has begun by then, and goes on by itself.
  const { said, why } = await chrome.runtime.sendMessage(wish).catch(() => undefined) ?? { why: "The browser did not wait for it. What was begun goes on." };
  if (!said) {
    return lost(why);
  }
  if (said.ok) {
    show(said);
    // The file manager is in front by then.
    setTimeout(() => window.close(), 1500);
    return;
  }
  const buttons = (said.choices ?? []).map(({ label, ...next }) => ({ label, does: () => ask({ address: wish.address, ...next }) }));
  if (said.command && !buttons.length) {
    buttons.push(copies(said.command));
  }
  show({ ...said, buttons });
}

// lost says what to do when the browser cannot reach the program.
function lost(why) {
  const command = "spoondrive extension";
  if (/not found|forbidden|not registered/i.test(why)) {
    show({ title: "This browser does not know spoondrive yet", text: "This command tells it where the program is, unless a company has turned that off in the browser:", command, buttons: [copies(command)] });
  } else {
    show({ title: "spoondrive gave no answer", text: why });
  }
}

// begin finds out what somebody wants to see: the link of the menu, or the page that is in front.
async function begin() {
  // Then this is a window of its own, which has its own width.
  const apart = location.search === "?apart";
  document.documentElement.classList.toggle("apart", apart);
  // Without an answer there is no link, and the page in front is meant. The version is for a worker that is older than this file.
  let link = await chrome.runtime.sendMessage({ do: "link", version }).catch(() => "");
  if (!link && apart) {
    // The window of the button was late, and has it by now.
    window.close();
    return;
  }
  if (!link) {
    const [tab] = await chrome.tabs.query({ active: true, currentWindow: true });
    link = tab?.url ?? "";
    if (!/^https:\/\/[^/]+\.sharepoint(-mil)?\.(com|us|cn)\//i.test(link)) {
      show({ title: "This page is not on SharePoint", text: "On one that is, this opens the same place in the file manager.", buttons: [{ label: "Open the folder", does: () => ask({ do: "open" }) }] });
      return;
    }
  }
  await ask({ do: "open", address: link });
}

begin();
