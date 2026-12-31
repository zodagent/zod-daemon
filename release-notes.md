Auto mode now does the whole job by itself, with far fewer chat-model calls.

- **The right tools are on offer.** The decision model used to be shown mostly Zod's own settings tools, so writing a file or going to a tab was often not a choice at all. The core tools are now always there, and the rest are picked by what the request is about.
- **Auto mode never asks and does not stop half way.** There is no "ask" step in it, a missing detail is chosen, and a run that would end with the job not done takes the next step instead.
- **Fewer chat-model calls.** Looking (a folder, a tab, a screenshot) costs none beyond the reply; the decision model picks the tab, and a listed file that the request names is opened without asking a model. On seven replayed requests with scripted models: 24 calls before, 11 after, and 7 done instead of 3.
- **Long results stay out of the context.** The models see a part; `result_read` reads on or finds a word, matching lines first.
- **Earlier chats can be read** (`chat_manage` recent and read, `chats_search` with snippets).
- **A chat can no longer lock itself** into answering only: steps of earlier messages do not count as going in circles.
- **Nothing is reported as done that was not.** A script that did nothing counts as a failure, `fs_write` with no content is refused instead of emptying the file, and a new file that is asked for by name gets a first version.
- **In Auto mode, reading may reach a path you name outside the chat's folder.** Writing, moving and deleting stay inside it.
- `zod_next` no longer answers "still working" at once after an answer.

Checked with the real models on file and shell requests only: browser and web requests were tested with scripted models. Windows and macOS build; they were not run.
