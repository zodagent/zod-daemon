Zod can now see what a web page answers, and choosing a folder opens your computer's own folder window.

- **The decision model sees the page.** It was shown only the first characters of a browser result, which are the form fields: prices stood on the page while it kept clicking. It is now told what is new on the page, what the fields hold, what can be pressed, and the text. The same flight search on a test page, with the real models: over 45 seconds without an answer before, 6 seconds and 5 steps with the right answer after.
- **Fewer chat-model calls in the browser.** The decision model picks what to click from the page itself, and a form with several fields is filled in one step.
- **A page that does not change is not clicked for ever.** After three such steps the chat model reads it and takes one step or answers.
- **A list is chosen from** (`browser_select`), and typing with no text is an error instead of "done".
- **The remaining prompts are rewritten**: the writing voice, the loop without a decision model, arguments, plan mode, background agents, and the longest tool descriptions.
- **The system's folder window.** The app (4.3.0 and later) asks the daemon for it instead of listing folders in the chat: the desktop portal on Linux (zenity or kdialog without one), the Finder's window on macOS, the folder dialog on Windows. Closing it changes nothing.
- **For MCP clients:** the hub has a new route, `POST /api/workspace/pick`, which answers with the path chosen. A daemon with no desktop (Docker, a server) says it cannot open a window.

Checked with the real models on a local test site in Chromium with the extension, and with a stand-in desktop portal on Linux. Web search with the real models was not checked. A real folder window has not been tried on any system; the macOS and Windows builds compile and were not run.
