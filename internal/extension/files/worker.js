"use strict";

const host = "io.github.kanggu12.spoondrive";

// version is that of these files. The program writes it here and into popup.js when it puts them on the disk.
const version = "0.0.0";

// A browser keeps the worker that it had when the extension was loaded, also when it starts again and the files are new ones. Loading all of it anew brings them.
chrome.runtime.onStartup.addListener(() => {
  if (chrome.runtime.getManifest().version !== version) {
    chrome.runtime.reload();
  }
});

// What stands in the menu of a link leads to SharePoint, or to it through the page that Outlook puts before each link.
const places = ["com", "us", "cn"].map((end) => `https://*.sharepoint.${end}/*`)
  .concat("https://*.sharepoint-mil.us/*", "https://*.safelinks.protection.outlook.com/*");

// link is what somebody has chosen in the menu, until the window of the button asks for it. begun is the same, until that window asks what came of it.
let link = null, begun = null;

// patience is how long that window has for it, in milliseconds. A browser that is busy, as one that has just started, can take its time. Or it shows no
// window and says nothing of it, or one that closes at once because another program is in front.
const patience = 5000;
const late = () => new Promise((over) => setTimeout(over, patience));

// ask has the program on this computer do something, and returns what it said, or why it said nothing.
const ask = (what) => chrome.runtime.sendNativeMessage(host, what).then((said) => ({ said }), (why) => ({ why: why.message }));

// old is whether that window comes from a newer version. It comes from the disk at each press, and this worker is from when the extension was loaded.
let old = false;

chrome.runtime.onInstalled.addListener(() => {
  chrome.contextMenus.removeAll(() => chrome.contextMenus.create({
    id: "link", title: "Open in the folder", contexts: ["link"], targetUrlPatterns: places,
  }));
  // The command that explains the installation waits for this. Without the program on this computer nobody hears it.
  const brands = navigator.userAgentData?.brands.map((b) => b.brand) ?? [];
  const name = brands.find((b) => b.startsWith("Microsoft Edge") || b.startsWith("Google Chrome")) ?? "Chromium";
  chrome.runtime.sendNativeMessage(host, { do: "hello", browser: name }).catch(() => {});
});

chrome.contextMenus.onClicked.addListener(async (on) => {
  // The folder opens whether or not there is a window to say so.
  const chosen = { address: on.linkUrl, outcome: ask({ do: "open", address: on.linkUrl }) };
  link = begun = chosen;
  // A browser without the button in view has no place for its window, and says so at once.
  const comes = chrome.action.openPopup().then(() => true, () => false);
  await Promise.race([comes.then((is) => is && late()), late()]);
  const is = begun === chosen && await Promise.race([chosen.outcome, late()]);
  if (begun !== chosen) {
    return;
  }
  if (is?.said?.ok) {
    begun = null;
    // A window that is still on its way says so too. Without the link it would take the page in front for what is meant, and open that.
    await Promise.race([comes, late()]);
    if (link === chosen) {
      link = null;
    }
    return;
  }
  // There is something to say, or it takes a while. The link is not in the address: another extension could open it with one of its own.
  link = chosen;
  await chrome.windows.create({ url: "popup.html?apart", type: "popup", width: 360, height: 300 });
});

// The window of a later version asks the worker of an earlier one after an update. What the two say to each other therefore stays as it is: the link for
// "link", and for everything else what the program said, or why it said nothing.
chrome.runtime.onMessage.addListener((asks, from, answer) => {
  if (asks.do === "link") {
    answer(link?.address ?? "");
    begun = link;
    link = null;
    old = asks.version !== version;
    return false;
  }
  // The window of the button closes as soon as another one is in front, such as that of a sign-in. Asked from here, the program goes on then.
  // What was chosen in the menu is under way already. "Open the folder" has no address, and then there may be nothing that is.
  const outcome = begun && asks.do === "open" && asks.address === begun.address ? begun.outcome : ask(asks);
  begun = null;
  outcome.then((is) => {
    answer(is);
    if (old && is.said?.ok) {
      // Somebody has what they pressed for. Now the new version can come, once the window has gone that says so.
      setTimeout(() => chrome.runtime.reload(), 2000);
    }
  });
  return true;
});
