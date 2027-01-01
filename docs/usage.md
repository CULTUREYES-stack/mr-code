# Mr. Code user guide

## Find your way

You can do everything in plain words. These are the places to look when you want to choose something yourself. Type `/` to see every command.

| You want to | Use |
| --- | --- |
| Talk an idea through before anything is built | `/mode` → Guided |
| Choose what may go ahead without asking | `/permissions` |
| Work in another folder | say so, or `/project <folder>` |
| Read the study, the design or the plan and approve it | its card; `/plan review` reopens it |
| See what is built and what is proven | `/proof` |
| Stop, then continue | Esc, then `/work` |
| Take back the last change to files | `/undo` |
| Open or remove an earlier chat | `/sessions` |
| Choose the models | `/model`, or `/team` for the whole team |
| Change a limit, a wait or a size | `/settings` |

### Mode and permissions are two different choices

**As light or as strict as you want.** An order is done right away. A fault in one small spot is fixed once its cause is found. Something you want tried is tried in a copy. Everything else is studied first; then Mr. Code proposes the plan it needs, and your choice wins. To go lighter: run one model alone (no advisors, and `/orchestra` set so Main makes the edits), type `/plan skip`, or use `/discuss` to only talk. To go stricter: add advisors and a Coder in `/team`, and choose **Guided** in `/mode`. One thing does not change: once a plan runs, a task is done only when its check passes.

`/mode` is how you talk to Mr. Code: **Guided** talks an idea through first; **Developer** (the default) does small orders right away and makes a plan first for something to build.

`/permissions` is what Mr. Code may do without asking you in this project. It stays set when you come back to the project or resume one of its chats, and a project that has no level of its own starts with the last one you chose:

| Level | Goes ahead by itself | Still asks you |
| --- | --- | --- |
| Ask each time (where a new install starts) | reading the project | file changes, commands, the web, other folders |
| Allow file changes | file changes in the project | commands, the web, other folders |
| Allow everything that can be undone | file changes in the project, the web, reading another folder, most commands | a push, a deletion, a publish, a website, your browser or screen, a change in another folder, a key found in your files, a command in the background, a rules file, a file the open plan has not finished, connected tools (MCP) |
| Trusted | every step, and commands run with your whole account, outside the sandbox (inside it while "Leaving the project" is set) | only what a proof stands on: tests that got weaker and could not be put back, a key left in a file, something private in what ships, approved data that changed, and a release that only builds with your real keys; moving this conversation to another project; and every restriction you set |

Below Trusted, a change to a rules file, weaker tests, a file the current task does not list, going without a study and design where one is due, reading another agent's private chats or those of your other projects, your own browser, this computer's screen and mouse, and a command outside the sandbox ask you, until you allow them for the session or always. Your "never allow" rules refuse at every level. Shift+Tab steps through the levels. Any level other than the first shows beside the name at the top: **Edits**, **Auto** (everything that can be undone) or **Trusted**.

**Restrictions** (`/permissions` → Restrictions) hold at every level, Trusted and an unwatched run included, in every project. Each row is yours: as the level says, ask me first, or never.

| Restriction | At the start |
| --- | --- |
| Deleting or overwriting | as the level says |
| Pushing, publishing, deploying | as the level says |
| Leaving the project: a change in another folder, or a command outside the sandbox | as the level says |
| Using a key he found: a command given a key or password that is in your files, or a release that only builds with your real keys | as the level says |
| Your browser, screen and websites | as the level says |
| Connected tools (MCP) | as the level says |
| Moving to another project: this conversation leaves the one you opened | asks you |
| Something private in what ships | asks you |
| Approved data that changed | asks you |
| Keys and passwords | hidden, and kept out of files, builds and commits |
| Proof and advisors | always on |

With "Leaving the project" set, commands stay in the sandbox at Trusted too, where the system has one. A command is judged by what it says: a script that deletes a file as part of its own work is not seen, and `/undo` covers that. An "always allow" for the very thing (`git push`) is your exception; one for `git` in general is not. A command gets only the found keys it names, and its card says so; a script that opens a file holding a key by itself is not seen. While Mr. Code runs, only your pick in this list loosens a row.

### How something new begins

Before anything is planned, Mr. Code makes sure it understood you:

1. **You talk.** Mr. Code says back what he understood in the chat, looks into it, tells you what he found and what is still open, and asks. You talk as long as you like. Questions for you are asked in the chat. The study then comes to its card, with anything still open first, and you say yes there or keep talking.
2. **The study** sums up what you settled, what was looked into and what the advisors said. It always takes the same seven steps: what you want, what it is made of, what matters most, how it was looked into, what was found, what follows, and what you left for later. What was found holds what you discussed, his own findings and what the advisors said. It ends with what was found in short, what he recommends and what the advisors recommend where it differs; no part of it is a plan. The card opens with the short part: anything still open, what you want, what matters most and what follows; the rest is below it. What it must find out follows from the project and the change: who uses the files, what an app's people struggle with, who calls a service, a real sample of the data, results known to be right for a calculation, today's measurement for a model, what a library promises its callers. Each finding names the command, file or address it came from, or says there is none and why. Mr. Code can try something in a copy of the project that is thrown away, for as many seconds as its card says. It opens in its card: say yes, or keep talking. Once it is sent, nothing more runs until you answer.
3. **Which plan.** Apart from the study, Mr. Code proposes one of three and you choose:
   - **Full plan**, for what is new or large: requirements, design, tasks. The next two steps are its own.
   - **Fix**, for debugging or a fast fix: what was found, where it is, and tasks that change only those lines. It has the same card, lock, checks and proof, only simpler: a task that touches a file the plan did not locate is sent back.
   - **Open**: no plan. You go on together in the chat, back and forth, as long as it takes.
4. **The map and design.** It is shaped by what is made. Where people meet screens: each person's way through, every screen with its states and the words people read there, the languages and the look. Without screens (a service, data, a calculation, a model, a library): what goes in, what comes out, and what whoever relies on it gets when something fails. A project with both gets both. Every design says what may change, what must stay true and how that is shown, and for each decision what it rests on, what was turned down, and what would show it is wrong. Then how you will see it running, and the **live test as a user**: how a real person gets the finished product, their whole way through it, what must be ready to publish it, and what only you can do (an account, a key, a store listing). Its card opens with what was decided and how you will see it running. When it passes, scratch files, test data and running servers are cleared away. It opens in its card.
5. **The plan**, which has to name every screen you approved, or say why it is left out. It brings together what you mean, what was found and what can really be done; its tasks and tests come from that. Only you give an exception to a clear rule of yours. Every condition in it has a number, the fact it rests on, and the task whose check proves it, and a task that builds on another says what it takes from it. Everything that must stay true and every failure in the design is a condition too, in the words you approved: Mr. Code writes them in himself. A plan that leaves out something you accepted cannot be locked. To drop a condition, say so: the plan then names it under "Not in this plan" with the reason, and the card shows it gone. When you approved a design, its last task is the live test as a user: it serves every requirement and its check runs the finished product the way a person gets and uses it. A plan without it is sent back before you see it.

The study is research, and a document of its own: your yes keeps it in the project, in `.mrcode/studies`, one file for each study. It is not part of a plan, and cancelling a plan never touches it. The folder is left out of git until you decide otherwise (delete its `.gitignore`). What was found goes into the plan as its **requirements**; those are what the work is held to.

Each build has a blueprint of its own: its requirements, design and tasks. They stay with every step until its final proof passes. Then that blueprint is closed and filed, and nothing follows it any more. `/plan study` and `/plan design` show what you approved. When the work itself shows a decision of the design wrong, the work stops and the corrected design comes to you with the reason; the revised plan follows your yes. The card shows what the new design drops, changes and adds. Until the revised plan is approved nothing more is built on the old one; `/plan cancel` keeps the old plan, with the design it was made for.

For a fix, Mr. Code finds the cause first (he reproduces the bug, reads the error or the log). The plan of a fix also says what must stay as it is. Each check proves the fix, that what stays still works, and that the project's own tests still pass, and when you meet the change, the last task walks only that part as a user. A full plan for a small edit may come without a map and design: its card says so, and you can answer **No, study and design it with me first**. Mr. Code reads the project for who uses the files that change, and weighs what is still unknown and whether it can be undone. **Before you say yes** on the card holds only what you should know: what cannot be undone, what is not known yet, and your data where the work touches it. When the work is new, or something in it is unknown or cannot be undone, Mr. Code asks you, with those facts, before he skips the design; at trusted he decides. To go straight to the plan yourself, say so or type `/plan skip`.

`/plan cancel` drops the way to a plan: the drafted plan, a study or design waiting for your yes, the choice, and a design approved for a plan that never came. A study you closed stays, and you can still choose a plan for it; `/plan cancel` once more drops that choice too, and its document stays. Mr. Code is told, so it does not go back to what was dropped. A plan already open stays; `/unlock` files it unfinished. Mr. Code can also suggest this, or going straight to the plan (`/plan skip`): he names what goes and why, and nothing goes without your yes.

### Answering a plan

When a plan is drafted, its card opens under the reply. Type a letter to leave it and answer in your own words, or press Space to write with your choice; **Plan ready** above the prompt or in the footer, or `/plan review`, opens it again. PgUp and PgDn move through it. Then pick an answer:

1. **Yes, start, and ask me before each change.**
2. **Yes, start, and let file changes go ahead without asking.**
3. **Not yet, keep talking about it.** Nothing starts. Say what you want changed in the chat, and review the plan again.

A plan that changes an earlier one opens with why, in two plain lines, and with which tasks are new, changed, removed or stay finished. A finished task keeps its tick only with its own scope, files and check. One that is asked for something else is built again, and what was built before does not prove it. A task that stands on it, takes something else from the tasks before it, or rests on a line of the design that changed loses its tick too and is checked again: the card says which, and why. A task beside them stays finished. Every check still runs again at the end.

When you change the idea itself, who it is for or how people use it, say so in the chat: Mr. Code corrects the study with you first, and then you choose. Something new while a plan is open goes the same way: it is studied, Mr. Code says what he found and recommends one of three, and you choose. A full plan and a fix both go into the open plan once you approve the change, and what is built stays. Until its design or plan waits for your yes, the work on the open plan goes on whenever you ask; then it waits for your answer too. Open leaves the plan as it is, and you go on talking. There is never a second plan beside it. When the open plan is proven before you chose, the idea becomes a build of its own, with a new blueprint. To start something separate at once, `/unlock` files the open plan unfinished. To keep the open plan after all, type `/plan cancel`. While a plan is open, the card also has **No, set this aside and go on with the open plan**.

Before you see a plan, Mr. Code tries it against the rules the work runs under: a check it would refuse to run, or a file list that names no real path or a protected file, goes back to the model. When he corrects a plan, a study or a design line by line and one line does not fit, what fits goes into the card and only the lines that do not fit go back to him, with their reason; what you see stays the text his corrections are made in. What is only the form of a study, a design or a plan, such as a missing label or a link between a task and a requirement, is a note: Main reads it once and decides, and your yes is never refused for it. Once you approve a plan, only you can change it: a check that has to change or a different scope waits for your yes in the plan card, which shows the old check beside the new one, at every permission level. When the work needs a file the task does not list, a card asks you, and your yes adds it to the task; at trusted it is added and you are told. Individual file requests follow your scope permissions.

When you have already allowed file changes or more, the first two become one answer: **Yes, start the work.**

### When Mr. Code asks you something

What asked you waits for your answer; other tasks go on. While a question or a plan is open, the wheel over the chat above it scrolls the chat, so you can read what led to it; over the card it pages the card. If you close a question with Esc, Mr. Code says what it needs and what you can choose, and stops there; nothing goes on until you write. While a plan waits for your yes, saying "continue" opens its card.

A card takes your words with your answer: press Space, write ("yes, and use blue"), choose with `↑` `↓`, and Enter sends both. On a question you just type. A key card takes only the key. On the phone, write in the box on the card, then tap your choice. Mr. Code reads the words once. If you leave the card without answering, they go back to the message box.

### Talking while it works

You can always talk to the main model, whoever is working: the Coder, several Coders, the advisors, a check or a long command. Write as you would in any chat ("stop that part and change the color first"). It answers while the work goes on, and it can stop or redirect what runs, pause a Coder and let it go on, or line up what comes next. A task that was stopped or paused is never shown as done, and Mr. Code does not end his turn while a Coder, an advisor or a check he started is still at work. A command that moved to the background goes on by itself, and he reads how it ended.

A message you type while Mr. Code works shows as `You · waiting` until it is read, between two steps. Nothing that runs, an install for example, is stopped for it unless you choose: `Tab` stops the step and sends your message now (in conversation; while a plan is built, Main reads it at once anyway), and `↑` with an empty box takes the newest waiting message back so you can change it. While a Coder builds, Main reads your message at once and can pass a correction on: the Coder reads it before its next step, and nothing is stopped. Main's own commands run beside the Coder too; a file of a task being built is closed to every other command until that task ends, and can still be read. Where the system has no sandbox (Windows, or Linux without bubblewrap), and on Linux for a file that does not exist yet or a folder that holds one, Mr. Code notices the change after the command and asks you to add the file to the task; after a no, or when the file belongs to another task, it is put back.

A command that goes on by itself (a server, a watcher, a deploy, a long build) can run in the background, so the conversation goes on. Mr. Code starts it that way when it should, `Ctrl+B` moves a command that is running now there, and a command still running after a minute (`background_minutes`) moves there by itself (one the model gave its own time limit is waited for). The footer shows how many run, and a click on it opens `/shells`, as `/shells` itself does: read what one has written, type a line into one started in the background (an answer to a question it asks, as `/shells 2 y`), or stop it with everything it started. Commands run without the terminal, so nothing they start can write over the screen; one that waits for a password typed in a terminal (sudo, an ssh passphrase) cannot get it there: run that one in a terminal of your own. When one ends, you see it, and Mr. Code reads how it ended and follows up. A plan's check always runs to its end in the turn and never moves. Below the trusted level, starting a command in the background asks you. When it ends, `/undo` lets you choose from files that changed during the command. Files another recorded step changed meanwhile are left out. Every shell is stopped when Mr. Code closes or opens another project, `/new <folder>` included.

`/btw` opens a side chat in its own card. It reads the project and what the work did so far, answers you, and changes nothing. What you type goes to that chat while its card is open. `Ctrl+S` sends the chat to the work, `Esc` closes it.

### Colors

`/theme` changes the text and the background of the whole screen. `light` and `dark` are the plain ones; `terminal` keeps the background your terminal already has.

A color means the same on every screen. Green: done. Amber: be careful, or it comes back to you or to him. Red: broken, or left open. Each has its own mark too, so nothing rests on color alone.

The colours come from cultureyes.ae: exact tokens where they read at 4.5:1 on their ground, and tints of the same hue where the exact site colour would fall below that — Mr. Code's readability rule for every theme; Nord keeps its own red, which is softer. The site's exact tokens are background `#FCFBFD`, ink `#0B0C14`, muted `#5F6168`, blue `#1494FA`, mid `#4161FB`, violet `#8531FC` and code text `#EDEEF7`.

| role | dark theme (ground #0B0C14) | ratio | light theme (ground #FCFBFD) | ratio |
|---|---|---|---|---|
| background | `#0B0C14` (site ink) | — | `#FCFBFD` (site background) | — |
| text | `#EDEEF7` (site code text) | 16.9 | `#1B1F24` | 16.1 |
| accent | `#B68BFF` (tint of site violet `#8531FC`) | 7.5 | `#4161FB` (site mid, exact) | 4.7 |
| muted | `#A2ABB5` (tint of site muted `#5F6168`) | 8.4 | `#5F6168` (site muted, exact) | 6.0 |
| tool | `#5CB5FF` (tint of site blue `#1494FA`) | 8.8 | `#0E7490` | 5.2 |
| done | `#3FB950` (tint of `#1A7F37`) | 7.7 | `#1A7F37` (exact) | 4.9 |
| danger / deleted | `#F47067` (tint of `#CF222E`) | 6.8 | `#CF222E` (exact) | 5.2 |
| brand mark C✓ | `#1494FA` and `#8531FC` (exact site blue and violet, large bold) | large | same | large |

The other themes are `monokai`, `ocean`, `nord`, `cyber` and `terminal`. Tests hold each value of every theme and how well it reads on its ground.

### Giving a key

When something needs a key, Mr. Code opens a card that says what it connects and where you find the key. You type it there and only dots show. The commands that run in this session can use it. It is cut out of everything the models, the screen, the saved chats and the log see. Never paste a key in the chat; if you do, the models see only a name for it.

When the app needs the key again later, Mr. Code keeps it in the project's `.env` file and makes sure git leaves that file out.

A key already in a file, in a message or in a command's output is treated the same way. It is shown as a name such as `[FOUND_KEY_0A1B2C3D4E5F]`:

- A command reads it as `$FOUND_KEY_0A1B2C3D4E5F`.
- Written back into the file that holds it, the name is the key again, exactly as it was. It is not written into any other file.
- A commit that would add a key, or a new `.env` file, is stopped.
- When a command writes a key into a file, that file is put back as it was before the command, as a step of its own that `/undo` takes back. Where no copy was kept, or the command ran in the background, Mr. Code is told to take it out. This look takes at most a second, so in a large project a file can wait for the final proof.
- What a command prints shows the values of your `.env` files by name (names in capitals, values of 8 characters or more), a login with an ordinary name included. Values that only say how the project runs (a mode, a port, an app name) and everyday words (`DB_USER=postgres`) stay readable; an everyday word is hidden only next to its name.
- The final proof looks in every file, what was built included (not in installed packages, `.env` files, files over 64 MB, or keys the last commit already holds), and does not pass with a key in it. If one belongs there, you say so once.
- What a plan ships is built in a clean copy at the final proof, the way who gets it would: it must build there and hold every file the plan names. A copy can never change the project: linked build folders such as `node_modules` stay the project's, so an install step like `npm ci` cannot empty them. With private files in the project it is built a few times, to look inside it. A private file is left out whenever the product still builds and works without it, and you are told which; the release stops only when it cannot, and names the file and what uses it. What was built is then used once the way who gets it would, in that same copy cut down to what ships and the packages built there, and with the rights others have on this computer: a file only you can read fails there. The plan says how, with `used by` on its Ships line. The copy holds made-up keys of the same shape, so that build does not act in your accounts; a password made of everyday words, a binary file and a file over 4 MB keep what they hold. When it cannot build without the real ones, Mr. Code is told to find a way that needs none; if there is none, you are asked, at every level.
- Mr. Code knows keys by their shape (`sk-…`, `sk_live_…`, `ghp_…`, `AIza…`, private key blocks and others), by the setting they are given to (`API_KEY=…`, `"password": "…"`), and by the project's `.env` files. A key of an unknown shape under an ordinary name is not recognised.
- In /settings, Keys found in files chooses hidden (the default) or shown. Shown turns all of this off, the made-up keys in a build included, except for keys you typed in a card, which stay hidden on screen.

### Your project's rules

`MRCODE.md` in the project's folder holds its rules. Mr. Code follows it in every step and changes it only after your yes. Tell it a rule in your own words and it offers to write it there. A rule for every project goes instead in your own `INSTRUCTIONS.md`, in Mr. Code's folder on your computer; Mr. Code offers that too, and never mixes the two.

Below your rules, Mr. Code keeps the project's record in the same file: the approved plan, notes worth keeping, and a dated log (plan approved, each task proven, plan changed or closed). He writes it himself, between two marked lines; the file tools cannot edit it (a command outside the sandbox could), and the plan written there changes only when you approve a new one. Writing the record never counts as a change to your project's files, and `/undo` puts back your rules while the record stays. `AGENTS.md`, `CLAUDE.md` and `GEMINI.md` belong to other agents: they are read as notes, and a plan quotes the ones you agree to. `/instructions` shows them all.

### Answering an approval

A command or a file change offers four answers: once, for this session, always, or no and say what to do instead. Always holds in every project for a command, a site or a server's tool, and in this project for a file change. For the web, "this session" covers every page and search, and "always" covers that one site. Looking in another folder is allowed for this session or always. A change outside the project, which `/undo` does not cover, offers once, this session for that folder, always, or no; a command that changes another folder is asked for each time. To decide a command before it is asked for, open `/permissions` → Commands. `/rules` shows what you always allowed and removes it.

When work on a plan needs a file its current task does not list, a card asks you. Your yes adds that file to the task and the work goes on; "this session" and "always" do the same for any other project file a task needs, and no keeps the task to the plan. The plan stays approved either way.

A question is not an approval. When it has ready answers they are listed: arrows or a number choose one, or type your own.

### Small orders, and other folders

Ask for something small (move these files, delete that folder, fix this line, run the tests) and it is done in the chat, asking by your permission level. A plan is for building something.

Name another folder and Mr. Code reads it from where you are, after your yes; the open project does not change. Ask to work in it, or to make a new one, and it becomes the open project, with this chat and a plan still waiting. `/project <folder>` does the same and asks whether the chat comes along. Places that hold keys and logins are never read by the file tools or in the sandbox; a command outside the sandbox can reach what your account can.

Mr. Code searches the web through your model provider when it is OpenRouter, OpenAI or Anthropic; the search is billed by the provider and counted in `/usage`. With another provider it can open pages you give it.

## Project continuity

- Use `/new` to start a fresh session in this project, or `/new <folder>` to start a new project (a name alone is a folder beside the open project, made if it is not there yet). `/clear` also starts a conversation. Use `/sessions` to see this project's conversations by name (the model names each one from what it is about), then your other projects, from the home folder too. Pick a chat, then **Open** or **Remove**. A chat of another project opens in its own project, or you bring a copy here; when a project moved to a new folder, bring its chats and plan along. `/sessions latest` goes straight to the most recent one. `/resume` still works as an older name. Typing in the list searches the chats of every project. Mr. Code himself searches this project's chats; before he looks in your other projects' chats, he asks you. A continued conversation goes on in the same saved chat.
- To remove chats you no longer want, pick one in `/sessions`, then **Remove**, or pick **Remove all** at the end of a project's chats. It asks before anything goes. A project with no chats left leaves the list. The project's files and plan stay. A chat open in another Mr. Code window is not removed until you close it there; while a window of an older version is open, no chat of its project is. A removed chat cannot be brought back. `/doctor` reviews setup, storage, and instruction files; `/doctor clean` removes the files `/doctor` lists as leftovers (old outputs, pieces of deleted chats, empty state); the chats, plans, settings and undo history of a project whose folder was moved or is on a disconnected drive are always kept. `/doctor organize` provides a cleanup proposal without editing files. `/instructions` lists the rule files: read one, remove it, or ask for a cleanup proposal.
- Lock `REQUIREMENTS.md`, `DESIGN.md`, and `TASKS.md` from the project root with `/lock`, or lock a single file with `/lock path/to/blueprint.md`. It needs all three; without them, name one file. The files go through the same check and the same plan card as a drafted plan. Use `/unlock` before locking a revised snapshot. Each request gets the locked blueprint; `AGENTS.md`, `CLAUDE.md` and `GEMINI.md` in any folder are named as information, and the plan quotes the rules you agree to.
- Each message of yours and of Mr. Code shows when it was written beside the name: the time today, the day and time before that. Resumed chats keep their times.
- Each notice shows when it came, and each finished step says how and when it ended, after how long it took: `done at 14:32`, `failed at 14:32`, `stopped at 14:32`. The phone shows the same times.
- Send a message during a run to steer it before the next tool, or press Esc to stop. Start `mrcode -c` from the same project directory to reopen its latest session, then send a message to continue. Completed tool results are saved locally. If a run stopped before a result was recorded, Mr. Code shows the outcome as unknown. Use `/diff` to inspect changes against Git HEAD, including new files that Git does not ignore.
- Sessions are saved in the operating system's user configuration directory. They contain conversation and tool output. A resumed chat goes on with the provider and models it was using, whatever another window uses now; `/model` changes them. A new chat starts with the ones the project used last.
- `/undo` and `/redo` preview the latest recorded step. They need git installed, and leave out dependency and build folders. For a command or Git step, choose the file to undo or confirm all listed files. The list can include your own saves during the command. Redo covers only files actually restored. An excluded edit carries a warning, and the preview identifies an earlier step if one is available. A file you changed by hand since is left as it is and named. Small files git ignores, such as a local database, are kept too (up to `checkpoint_file_mb` each, 20 MB unless you change it, the smallest folders first, 500 new files and four times that size at a step; what is left out is named before you undo), and Mr. Code is told when a command changed one. Checkpoints are kept in Mr. Code's own store, never in the project's git, and work in folders without git; private files are not kept, and files over `checkpoint_file_mb` are named. `/rewind` also clears the undo history; `/doctor` shows its size. `/rewind chat` forks the conversation at its last prompt.
- `/proof` shows each task's state and its check. Only "proven" says the check passed on the files as they are now. Check the command and what it covers before relying on the result. `/review` uses the same project diff as `/diff` and reads the recorded command results.
- `/fresh <note>` starts a new context with your note, and the plan's proof when one is approved. When Mr. Code asks for a fresh context, `/fresh` alone takes his note. `/handoff` exports the conversation, tool results, blueprint, and project diff to a local file. `/import <file>` restores the conversation without applying source changes. Review a handoff before sharing it because it can contain source and command output.

### Chats from other agents

`/import chats` lists the chats Claude Code, Codex and OpenCode kept for this same folder. Pick one, or import them all. Each comes in whole: what you said and what the agent answered, with each tool it used named on its own line (tool outputs and hidden thinking stay out), and keys hidden. They are kept in Mr. Code's store on this computer, apart from your own chats, and never in the project's files. The model reads them when the work refers to what was said there, and searching the conversation looks in them too. Importing a chat again replaces it, so nothing is there twice. **Recap the imported chats** asks the model for one recap of them all (it costs a model reply; the list shows how much there is to read), and the recap stays in your chat.

### Reading the screen, and how he finds code

- Verbose: `/activity full` (or `/settings` → Tool detail → full) shows every step with its output; `/activity normal` goes back. It changes only what you see: the model, the plan and the summary stay the same.
- The model's thinking is open while it thinks: its newest lines, as many as your window has room for. When it is done, its last lines stay, and a click or Ctrl+O shows all of it. A command and a change to a file look the same: the name of the step, a few of its lines, and in a change what went out in red and what came in in green. Reads and searches stay in one line. `/settings thinking_lines 0` folds them all into one line each. The phone shows it the same way. Models that keep their thinking to themselves show none.
- An open card (a task list, /status, a side chat) scrolls with Page Up and Page Down, with the mouse wheel over it, and with ↑ and ↓ when nothing is typed: some terminals, such as macOS Terminal, keep Page Up and Page Down for themselves.
- Drag over the chat to copy it. The selection goes on while you scroll: turn the wheel during the drag, or hold the pointer past the top or bottom of the chat.
- In the message box, select with a drag, a double click (a word), a triple click (the whole message), or Ctrl+A at the start of a line (the whole message). Backspace deletes it, typing or pasting replaces it, Ctrl+X cuts it. ↑ and ↓ move through its lines, and from the first or last line to your earlier messages; what you typed comes back. The wheel over a long message scrolls it.
- Use the mouse wheel or Page Up and Page Down to read earlier output while a response streams. Scroll back to the bottom, press Ctrl+L, Ctrl+End or End (with nothing typed), or click "↓ Latest" at the bottom right of the chat (shown while you are scrolled up) or "follow output" in the footer to follow new output. Ctrl+O unfolds tool output or a long message to or from an advisor, and Esc folds it again without stopping the work. Launch with `--inline` for native terminal scrollback.
- When a conversation outgrows the model's room, Mr. Code writes a running summary of your requests, decisions and findings; `/compact` writes it now, and words after it say what to keep (`/compact keep the API decisions`). Every message stays saved and searchable, and the blueprint is always sent whole.
- Use `/context` for the model, workspace, and context summary, `/permissions` to choose what may go ahead without asking, and `/model` to choose a provider and model.
- The project map reads the project's source files, tracked or new, but not ignored, as syntax trees: what each one declares, who uses it and what it uses, the most used files first. It knows about 200 languages, and nothing has to be installed. When a language server is installed (gopls, pyright, typescript-language-server or rust-analyzer), the model can also find definitions and references with code navigation. With **Errors after edits** on in /settings (off at first), after each edit it also gets the errors the server finds in that file (`edit_check_seconds`). Mr. Code says each time it starts a server, and the server stops when Mr. Code closes.
- Before a study, Mr. Code reads who uses what would change, and who uses those. He finds them by name in the project's text and, where a language server for the file is installed, in the code itself; the card says which. Such a server runs the project's own code: where there is no sandbox it starts only after the yes a command needs, or when you turned on errors after edits. The two are joined, so a server that finds nobody takes nobody away. Where there is no server, or it could not answer or finish within 20 seconds, the callers are read from the syntax tree by their names, and the card says so. In a large change a server is asked about the first 200 names and followed through 100 callers; the rest is found by name, and the card says so. Finding nobody is never told as nobody.
- In a project of more than 400 files, a text search that finds nothing names the closest files, by their words and by their meaning. The small model that compares meaning is part of Mr. Code and runs on this computer: the files are read as they are now, private ones never, and nothing is sent out.
- Library documentation comes in the version the project has. Mr. Code takes it from the installed copy, or from the lock file, and shows what the library itself says about the thing asked. A copy outside the project is read with your yes, like any other folder. When nothing is installed he gives the page for that version, and when only a range is written he says the version is not known. It reads Go, JavaScript, Python, Rust, Ruby, PHP, Dart, Elixir, Swift, .NET and Java projects.

## Install options

Run `mrcode --version` to verify the installed binary. On startup and every few hours, Mr. Code checks for a newer stable release. He shows it on the start screen, in the footer, once in an open chat when no turn runs, and in every new session. Nothing installs on its own: `/update` installs it while you keep working, on macOS, Linux and Windows, and `/update later` puts it off for this session, until a newer one is out. Once it is in place, the footer says it is ready: `/restart` opens the new version in the same project, on the same chat, with the same permissions. An install made by a package manager is updated with it instead. Updates preserve saved sessions, provider settings, credentials, and project files. Set `MRCODE_INSTALL_DIR` for a custom directory or `MRCODE_VERSION` (such as `v1.6.0`) for the installer to take a particular release; `/update` always takes the newest. Every installer checks `checksums.txt` itself before anything is unpacked: a signed release is verified with the release certificate in [scripts/release-cert.pem](../scripts/release-cert.pem), and when a release has no signature its checksum is matched against the pin in [scripts/checksums.pin](../scripts/checksums.pin), fetched from the repository rather than the release. A tampered archive or checksums file stops the install. You can inspect the installers in [scripts](../scripts) before running them. To remove Mr. Code, run `mrcode uninstall`: it ends the schedules and removes the program. `--dry-run` shows what would go, and `--purge` also removes chats, plans and settings. `~/.mrcode` (your servers, skills and plugins) and the keys in the credential store stay, and it says so. An install made by a package manager is removed with it; `/schedule remove` ends the schedules first. `mrcode licenses` prints the licenses.

## Phone remote (Nod)

Connect your phone to Mr. Code and go on with your session from there. The computer stays on with Mr. Code open; the phone is just a window onto the session running there.

### Turn it on

Type `/remote-control` in Mr. Code. It shows a QR code to scan, the address, and a 6-digit pairing code (works once, expires in 10 minutes). Scan the QR with your phone camera, or type the address, then type the pairing code.

A paired phone stays paired, also after closing the page or restarting the computer, until you unlink it.

### Add it to your home screen first

A phone keeps the Home Screen app's sign-in apart from the browser's, so pair from the Home Screen app itself:

1. Open the address in the browser.
2. iPhone: Share → Add to Home Screen. Android: ⋮ → Add to Home screen.
3. Open Nod from the Home Screen and type the pairing code there.

### Several windows, several phones

- Type `/remote-control` in every Mr. Code window you want on the phone. Each one shows as its own session.
- On the phone, tap the project name at the top to see the sessions and switch. A dot there means another session is waiting for you.
- Messages and answers go only to the session on screen. A message Mr. Code could not take, such as with no model connected, comes back into the phone's box; what is half typed at the computer stays as it is.
- The mic beside the box writes what you say, in your phone's language. Nothing goes until you tap Send. The phone's own speech service does the writing, so your voice goes to it (Apple or Google), not through Mr. Code. A browser without one shows no mic; the keyboard's own mic works too.
- Once a phone is paired, `/remote-control` in another window joins it quietly: one line in the footer, no card and no code. The phone link's own cards never show in the phone's chat.
- To pair another phone, type `/remote-control pair`: it shows a new code, and the phones already paired stay paired. `/remote-control unlink` forgets them all.

### What the phone needs

- A browser. Nothing is installed on the phone.
- Nothing else. Tailscale (free) goes on this computer only: it gives the phone an internet address to reach it. That address is open to the internet while the link is on; a paired phone or a code is needed to get in.

### From the phone

- Read the session's chat: its last 200 entries, a very long one cut; the computer has it whole. Under the project's name: what Mr. Code is doing now with its clock, and the permission level. Above the message box: the model, context, cost and running shells. Same facts and colours as the terminal's header and footer, drawn for the phone.
- When a plan is ready and its card was put away, **Review** under the project's name opens it again, as `/plan review` does.
- Type messages: they reach the same session as the terminal. A line typed on the phone runs as it would at the terminal, so `/` commands work too; type `/` to see them.
- Add a picture with the picture button: it goes with your next message, made smaller when it is over 1600 pixels.
- Answer approvals and questions: the card is the one the terminal shows, with the same options.
- The plan card, the lists (`/model`, `/settings`, `/theme`, …), `/connect`, `/btw` and the Status, Usage and State cards show on the phone while they are open at the terminal; tap a row or type in the box as you would press keys there.
- Give a key when Mr. Code asks for one: only dots show, the commands on your computer use it, the model never sees it, and it is kept only in the project's `.env`, if the app needs it. You can also type it at the terminal.
- Tap **Hide** on a card to read the chat behind it, and **Show** to open it again.
- Tap a step's line to see its output.

### Stop or forget the phone

- `/remote-control off` takes this window off the phone. Other windows and the phones stay. With the last window off, the internet address closes too; `/remote-control` opens it again.
- `/remote-control unlink` forgets every paired phone, takes every window off and closes the internet address.
- Closing Mr. Code does not close the address: use one of the two above.
- If the phone link restarts (for example after updating Mr. Code), the windows join again by themselves.

### If Tailscale is missing

1. Install Tailscale (free): https://tailscale.com/download
2. Sign in on this computer, then type /remote-control again.

The card also prints an address and a code that work in a browser on this computer while Tailscale is not set up.

### If Tailscale is installed but Funnel is off

Open Tailscale on this computer, or run `tailscale funnel 8790`, then type `/remote-control` again. The card shows the exact reason Tailscale gave.

### Already inside Mr. Code

Nod is inside `mrcode`: there is no separate download and nothing else to install. Every install includes it, on macOS, Linux and Windows.

## Connecting a model

`/connect` sets up OpenAI (Chat Completions or Responses), Anthropic, Alibaba Cloud Model Studio, Groq, Amazon Bedrock, Azure OpenAI, Ollama, Together AI, Requesty (`/connect requesty`, or `/connect requesty-eu` for its EU address), OpenRouter, or a custom OpenAI-compatible endpoint.

- For Alibaba (`/connect alibaba`) you paste a Model Studio key of the international (Singapore) region, or set `DASHSCOPE_API_KEY`. Its prices, context sizes and what each model takes come from Alibaba's own list; a price that differs by the hour is shown at its dearer one, and one that grows with the length of the request as "from". For another region or your workspace's own address, use the custom endpoint: it is recognized as Alibaba. Regions priced in yuan show it in yuan, and it is not counted in the dollar total.
- For Bedrock (`/connect bedrock`) you choose your AWS Region from a list (or type one), paste a Bedrock API key (or set `AWS_BEARER_TOKEN_BEDROCK`), and choose from the Region's models, Claude included. A few models AWS lists do not take the way Mr. Code calls Bedrock (Converse): AWS refuses them when you ask, and Mr. Code shows its words. A model that Bedrock offers through an inference profile is listed under the profile's ID, such as `eu.` or `global.`, which says where it may run. Models AWS marks as legacy are left out; `/model ID` still takes them. Bedrock's list gives no prices and no context sizes. A key that may call models but not list them works too: Mr. Code asks you for the model's ID. A team saved earlier on Bedrock's `/openai/v1` address goes on there unchanged.
- For Azure OpenAI (`/connect azure`) you give your resource name or address, your deployment's name as the model, and its key (or `AZURE_OPENAI_API_KEY`).
- The key you paste is kept for every project in your system's credential store. `/connect` with the same provider asks again: Enter keeps the key, a new one replaces it.
- For OpenRouter, Ctrl+B there opens the page where you create a key.
- A custom endpoint needs only its address and your key: leave the model empty and its list opens by itself, and when it shares no list, Mr. Code asks you for the model's ID.
- `/model` lists the provider's models by family (all Qwen together, all DeepSeek together) with the prices and context the provider itself reports, unchanged, a price for each request included ("Price unknown" when it gives none or does not say for how many tokens); choose one that supports streaming tool calls.
- Each project remembers its provider and model. Opening another provider, there or in `/model`, changes nothing by itself: your main model stays until you choose one of the new provider's models, and closing the list keeps everything as it was.

Credentials can come from the environment or the OS credential store. Linux credential storage requires `secret-tool` and an active Secret Service. Windows uses user-scoped DPAPI and macOS uses Keychain. `/status` shows the active connection, model choices, usage reported by the provider, and version.

| Setting | Purpose |
| --- | --- |
| `MR_CODE_BASE_URL` | Chat Completions API base URL. Without it a project uses the provider it used last, then the one you chose last anywhere, then the one whose key is kept. With none of these, OpenRouter or Anthropic when only its key is set (`OPENROUTER_API_KEY`, `ANTHROPIC_API_KEY`), else OpenAI. |
| `MR_CODE_MODEL` | Model ID to use at startup. |
| `MR_CODE_API_KEY` | API key for the configured endpoint. `OPENROUTER_API_KEY` also works with OpenRouter, `TOGETHER_API_KEY` with Together AI, `GROQ_API_KEY` with Groq, `REQUESTY_API_KEY` with Requesty. |
| `OPENAI_BASE_URL`, `OPENAI_MODEL`, `OPENAI_API_KEY` | OpenAI-compatible environment fallbacks. |
| `MRCODE_NO_UPDATE=1` | Do not ask GitHub for a newer release at startup. |
| `MRCODE_SANDBOX=off` | Run commands without the sandbox; each command's note then says so. |

## Working with a team

Use `/model <id>` to choose the main model and `/advisor <id>` to add a read-only one. Advisors look at the project as a whole: Mr. Code asks them about the study, the design and the plan before you see each one (and, for a change others use, nobody knows yet or that cannot be undone, for their own answer before they are shown the design), and about the finished work before it is called finished. Main leads that talk: he answers what they ask, and they can read once more with his answer, three rounds at most. Then he closes it and decides. The same holds for his questions during the work, for an objection to one of their tests, and for the finished work: after the third reading the tests made so far still run on every repair, and you are told that the last one was not read. What you change on a card goes to them before the card opens again. In between they are asked only when the work is stuck or has to leave what you approved. They are never asked again about a task that passed. Whoever builds follows the approved plan, and its checks decide when it is done. An advisor that stops, fails, says nothing, or answers about the finished work without opening a file has not read it: the card names who and why, and a plan is not closed as proven until each of them has read it, or you have changed or removed the one who did not. What the others said is kept, and only the missing one is asked again. Which advisors you have, or none, stays your choice.

`/team` shows the roles, with what each advisor has cost in this chat. Pick an advisor there to swap or remove it, at any time, also while the work runs; the change holds from the next question. `/advisor remove <id>` and `/advisor swap <id> <new id>` do the same, and `/advisor off` removes them all. The project remembers its choices.

Open `/team` to pick models for Main, Coder, and advisors. Use `/specialist <role>` to open the picker for a new specialty. `/orchestra <coder-model-id>`, `/advisor <model-id>`, and `/specialist <role> <model-id>` also accept model IDs directly. Main is the only model needed by default. It can ask an advisor or delegate a locked task on demand. Mr. Code asks before sending work to a different model that has not been assigned to that role.

A team can mix providers. In the picker for the Coder, an advisor or a specialist, Tab opens another provider: Main stays on its own, and that member is called on the provider it was chosen from, with the key kept for it. It gets the conversation and files its work needs there, as a backup model does. `/team` names the provider next to such a member. When Main moves to another provider, the team stays: each member is still called where it was chosen.

Mr. Code keeps a record of what each model has shown, for each role and provider, in every project: how many of its last steps were lost, how many of its tasks passed their check, and how long a conversation it has held. It holds counts only, never your work, in `models.json` beside your settings; no call is made to fill it. The picker shows it next to the price, the plan card shows the team's before the work starts, and `/team` → **What each has shown** lists it whole: what the provider says, what was seen, and what is not known. Calls that brought no answer (busy, no credit, not allowed, refused) are counted apart. When a Coder has lost steps or failed checks lately, or holds less than Main, Main hands over smaller steps with only the files they need; the requirements and the checks stay the same, and no model is ever changed for you. A model its provider lists without tools builds only when you say so. The task list names who really answered.

### Backup models

Free models stop at a limit, often in the middle of the work. `/backup` keeps a list of models that go on when one runs out, in your order and from any provider you have a key for: the same step continues with the same conversation, plan and files. A model with less room first gets the conversation summarized, as `/compact` does. One line says when another model takes over, the footer shows which one answers, and your own model continues when its limit starts again.

- **All free models** is one line in `/model`, `/backup` and the role pickers when a provider lists free models: one goes on when another stops, the ones that hold the longest conversation first. Chosen for a role, the first of them answers and the group joins the backup list. `/backup` lists each of them by name, on (●) or off (○): choose one to turn it on or off. Only models the provider prices at zero and that can call tools are in it, and it follows the provider's list as models come and go.
- The first line of `/backup` turns every backup off or on again; each model keeps its own choice. `/backup off` and `/backup on` do the same, and `/backup clear` removes the list.
- The list serves every role and every project. Only models you put on it are used, so a paid one is never used unless you add it.
- A model moves over when its provider says it must wait, refuses it three times in a row, or it cannot go on there: no credit or free allowance left, a spending limit reached, a refused key, a model not offered. A wait of 20 seconds or less is waited for on the same model. One that keeps refusing without saying how long rests 2 minutes, longer each time, up to 30; one without credit is tried again after 30 minutes.
- Some providers count all their free models together (OpenRouter does). Then the work goes past all of them, to the next provider on the list.
- A backup its provider refuses, for a wrong key for example, is passed over and one line says why.
- When the whole list has run out, Mr. Code waits and tries again, at most 5 minutes at a time, as it does without a list.

For delegated work, the Coder edits through the existing project tools and reports to Main when it is ready. Main reads the work first and hands back what is wrong; once it is right, its exact locked check runs once. The finished project is checked whole at the end. The same task list and proof record carry across sessions. Each new task starts fresh: its Coder gets the whole locked plan, the task with the conditions it must show, what the tasks before it left, and the end of its last failed check, not the steps of finished tasks. Main leaves those steps out of its requests too; your own words and answers always stay, and the saved chat keeps everything. When the plan does not fit a model whole, the work stops and asks for a model with more room; the plan is never cut.

Where the work stands is kept in plain words beside its proof: what is done, what failed and why, what is proven, what is open and what comes next. `/todo` shows it above the task list, the work shows it when it goes on, and a new chat or another model reads it. `/team status` prints the assignments, and `/orchestra off` returns editing to Main by default.

Main can send a reader first: he searches the project on Main's own model and brings back only the places that matter, so long searches do not fill Main's memory. An advisor gets the files the question names together with it, so he can answer from one request. He is the same advisor for the whole chat: what he read, said and objected to stays with him, also when his objection is answered, when the finished work is judged, and after you close Mr. Code and come back. He is told which files changed since, and holds to what he said unless a new fact changes it. The finished work he opens himself.

A command or check that runs for a minute or more says how long it took. A long check that passed is not run again beside every task: the final proof runs it.

While the Coder builds, Main holds the whole: your words, the study, the plan and what the advisors said. He reads what comes back against it, also when a check passed, and tells the Coder what is wrong, where, and the way. Words a check failed on are not handed over a second time.

Working alone (`/team solo`, or no Coder chosen), Main builds the plan himself and speaks only with you. He builds one task at a time: its check passes, and he goes on to the next. Nothing is handed over, and he brings in no other model: advisors read only when you set them.

With a Coder, tasks that need nothing from each other and change different files can be built at once: Main hands them over together, each to its own Coder. The Coders work at the same time, their edits and commands too, each on its own task's files. When Main hands over one task and another could be built beside it, he goes on at once and can start a second Coder on it. Coders handed over together are checked once all have reported, one task after another; one that started later is checked when it is done. While Coders work, Main reads, asks the advisors, who read at the same time, and hands over work; his own commands run beside them, closed to the files being built. A check waits until no Coder is changing files, and holds them until it ends. A file no task lists, changed while two commands ran, is settled before the check: you are asked as for any file outside the plan. When all have reported, each task's check runs alone, in plan order; after one fails, the next waits. `parallel_tasks` in `/settings` sets how many at once (3 at first; 0 or 1 = one at a time). The Coders share the project folder, so give each its own files. While a Coder changes files, Main reads and answers you but edits no file himself, until that Coder is paused, stopped or done. Each Coder is told which other files use the ones he changes, and a plan that changes what others use says what they keep getting. A change that cannot be undone, or a Coder that lately lost steps or failed checks, is built one task at a time, unless you set `parallel_tasks` to another number yourself.

A model's limits are its provider's: how much it holds, its longest reply, its prices and its effort levels are read from the provider's own list, and choosing a model says what that list gives. What a provider does not list is not made up: the price shows as unknown, and a limit is learned when the model says it is reached. `/settings` sets limits of your own, such as `max_output_tokens`, and `/effort` how hard the models think.

How hard the models think follows the change too. A level you set with `/effort` is used for every model, always, and `/effort own` keeps every model at its own level. With none set, a small change asks Main and the Coder for low, and a large one asks for high from a model that thinks less by itself, only where its provider lists that level and the model's own; every other model keeps its own. The card says which and why, and the checks stay the same.

On OpenRouter several companies can serve the same model, at different speeds and prices. `/route` says which one you prefer in this project: `fastest` (most words a second), `cheapest`, `quickest` (starts answering soonest) or `balanced`, OpenRouter's own mix of price and reliability, which is used until you choose. The fastest can cost more. Other providers offer no such choice in a request, so nothing is sent to them.

During a team run, the terminal shows the current role, tool activity, handoffs, and verification results. Model waits and locked checks continue until they finish, return an error, or you stop the run with `Esc`. A provider disconnection is reported with the retry reason. Recovery uses the actual error and current proof.

## Where commands run

Mr. Code can run several commands in one step, such as every lookup or every test. Each has its own approval and its own undo, a failure stops none of them, and your no stops the rest. One report says which passed and which broke.

The model's commands run in the system sandbox on macOS (sandbox-exec) and Linux (bubblewrap): writes stay in the project, the temp folders and the download caches (`~/Library/Caches`, `~/.cache`, `~/go/pkg`, cargo's registry, and the pnpm, yarn and bun stores).

- Npm uses Mr. Code's own cache, so what npm fetches is never run later by your own `npx`, and `~/.npm`, cargo's settings and bin, and `~/go/bin` stay closed (the download caches are shared with your own builds).
- A tool that keeps its cache in the home folder, like Expo, gets a private one.
- The project's rules files, its `.mcp.json` and its existing `.env` files are not changed by a command (a command can still read the project's own `.env`, as apps and their tests load it; keys in what it prints are shown by name).
- A command cannot add a git hook, and in a repository that already exists it cannot change git's settings or, on macOS, move the `.git` folder (an approved step of the git tool may change settings, such as adding a remote).
- Keys and logins (`~/.ssh`, the keychain, cloud logins, `.npmrc` and `.pypirc` tokens, other agents' sign-ins), shell history and startup files and the browsers' profiles are unreadable, and so are other agents' private chats until you say yes, and in Mr. Code's own folder the chats, logs and outputs of your other projects (each project reads only its own) and the keys, connected servers and sign-ins Mr. Code keeps for you.
- The network is closed unless the approval says it is open for that command.
- When the sandbox or the closed network is why a command failed, the result says so first.
- Reading elsewhere on the machine is allowed, as a build needs it (on Linux: the system folders and your home folder, not other disks); changing another folder takes your yes to a card that names it.
- On Linux a command sees only its own processes, and the project's `/tmp` stays between its commands. Linux keeps the rest of the home folder read-only and protects git's hooks and settings that already exist; a hook a command adds to a new repository is set aside, so git never runs it, and so is a rules file a command makes.
- The graphics chip is open to commands, and a command can run a browser for its tests once the network is open.
- Git that talks to a remote (fetch, pull, push, clone) runs outside the sandbox, as it needs your sign-ins; its card says so, and below trusted its first yes is yours.
- When the sandbox refuses something the work truly needs, Mr. Code asks to run that one command outside it and says why: your yes settles it, and the command then runs with your whole account. "Never allow" holds there too.
- Your own `!` commands run as you.
- On Windows a command runs below the level of your own programs, with no administrator rights needed. It changes only the project, a folder you say yes to, a temp folder of its own and the package caches, and the files that hold keys and logins are unreadable to it. Mr. Code tries once in each window whether this Windows also closes the network; where it does not, the approval says the network is open. For this he adds his own entries to the permissions of those folders and marks the places that hold keys: your account and your programs keep everything they had, and the first command in a large project waits while Windows writes it. Git's own Unix programs (sh, grep, cat, and git's hooks, which run in sh) cannot start in this sandbox: PowerShell's commands do the same, or your yes runs that one outside it. A disk that keeps no permissions (a FAT or exFAT stick) cannot be held: nothing runs there before you let it run outside the sandbox.
- On Linux without bubblewrap there is no built-in sandbox: the approval says so and the network is open.
- `--sandbox-image` below closes the network on every system, through Docker, and shows a command only the project.
- `--sandbox-image IMAGE` (also `--sandbox-image=IMAGE`) runs commands and a plan's checks in an existing local Docker image with the project mounted and no network; a command that asks for the network is refused.

## Discuss, build, and verify a locked job

`/mode` opens a list: Guided talks an idea through with read-only tools; Developer (the default) does small orders right away and makes a plan first for something to build. Use `/discuss <question>` for read-only investigation in either mode.

Use `/plan <idea>` to begin a blueprint in the terminal: the study comes first, then you choose the plan, as above. Read the draft and use `/lock draft` when you agree. You can also write the plan in a file of your own and use `/lock`. It holds the same parts as a drafted plan, and each task says what it changes and the command that proves it:

```markdown
- [ ] **1** Checkout works in the running app
      serves: R1
      touches: src/checkout
      scope: a person can pay and sees the receipt
      check: npm run test:e2e
```

`/lock` snapshots `REQUIREMENTS.md`, `DESIGN.md`, and `TASKS.md`. For a single file, use `/lock path/to/blueprint.md`. `/review` uses the configured review model on the active provider. Use `/model review default` to use your coding model for both. Switching provider endpoints or protocols clears the review selection.

`/work` uses the locked tasks, scopes, and checks to drive the whole project. If an attempt fails, Mr. Code changes its instructions using the recorded result.

- When a task fails its proof twice, each time on changed files, that task is not built again until Mr. Code says where the fault is: in the code, the check, the plan, the design, or a decision only you can make. You see that in the chat and in `/proof`, with what showed it. A fault outside the code opens that step again, and nothing more is built until you have answered; `/plan cancel` goes on with the plan as it is.
- While the work is built, each task runs its own check, and the finished tasks right before and after it are looked at again if files changed. Everything else waits for the final proof, which checks every task together on the finished work. When Main works alone, a check that just passed on these same files counts there and is not run again.
- It finishes when every check passes on the current files. A check that passes with its task's work taken away proves nothing, and Mr. Code tries that in a copy.
- When the plan builds something to hand over, the plan names what must never ship; the final proof builds it in a copy, looks for that inside, and makes the two mistakes a release has to survive: a private file added tomorrow, in any language, and public code that uses a private file, in JavaScript, TypeScript, Python, Go and Java. The same is done with a public file, so a clean answer means something; where that does not show in what ships either, Mr. Code says it could not be tried. Each try is a build of its own, so with many private files a few stand for the rest, and the others are named. This is done when the release runs a file the plan wrote; what `package.json` alone does is only looked into.
- The whole finished work is also run once from start to end to break it, every requirement in that one run, and everything that broke is shown and repaired together. It then goes over the whole result and gives you a closing report: what you have and how to open it, what nobody has tried, what waits for you, and the next step. If that look finds anything in your approved plan that is missing or different, however small, it is not left in the report as a gap: the plan stays open and a card shows the task that mends it. Approve it and everything built stays built, or type `/close` to leave the work as it is (while something is still unverified, `/close` says what, and `/unlock` files the plan unfinished).
- When the design had a live test as a user, that look walks it on the finished product. Proven means checked live, the way a person gets it; shipping it is suggested to you, one step at a time, as below.
- When a plan, a fix or a small change is finished and it has a page to see, Mr. Code opens it in your browser. Then he suggests the next step it needs to reach people: commit, push, deploy or store, and a look at the real address as a user. Each waits for your yes, and "not now" leaves it. Where the project stands is kept as one line in its MRCODE.md, so he can bring it up another day. The first time something goes live he asks only what matters there: where it lives, its data and backup, keys, domain, the cost a month. At the end he says how to update it and how to go back.
- When the end waits on something only you can do, the plan stays open until you answer.
- Anything else found that would stop, mislead or cost someone, or keep it from being published, is not only described: it is prepared in that same card as tasks with their checks, marked as beyond the approved plan, and your yes decides. After a fix it is only suggested to you in the closing report: a fix changes what it was for.
- Warnings that belong to no task are kept until then and shown in `/proof`.
- What this project taught is kept too, and given again when the same files are worked on: a check that failed on the work and passed once files changed, with what it printed, which files and the lines that changed, and the words you wrote on a card. It is also given when another check fails in nearly the same words. When the same failure comes back twice, it is dropped: it did not help. A finished job also leaves which of its checks took a minute or more, for the next plan, until a later job shows them quick. What a model only says it learned is not kept, and all of it stays on your computer. `/proof` shows the newest; `/memory` → What he learned here lists all of it, and removes what you pick.
- A task that fails stays the current task until its cause is mended; with `tries_per_task` you can set how many failures set it aside for the others. The final proof runs every check together, so the whole project, not one task, decides when the plan is proven.
- Use `/stop` or Esc to pause and `/work` to continue. Chat requests that make changes use the same rules.

A check that ends well does not show that a service answers or that a result is still right. So a plan for a service, for data, for a calculation or for a model also says how the work is seen, and so does any plan for work that has to be faster:

```text
runs: go run ./cmd/api
answers: http://localhost:8080/health ok

measure: python bench/score.py
result: within 0.5%, 20% faster, on the GPU
```

- **`runs:` and `answers:`** Mr. Code starts the program here, asks each address for its page, looks for those words, shows you what it answered, and stops it. Something else already answering at that address is never taken for your work. For a program that ends by itself, `answers: prints` and the words it must show: he runs it in a copy and reads what it prints.
- **`measure:` and `result:`** Mr. Code runs the command in two copies, with the files as they were before the work and as they are now. Every word it prints must be the same and every number within what the plan says (`exactly`, or `within 0.5%`). For something new, name a reference: `within 0.5% of ref.txt`, a file that task may not change.
- **`20% faster`** Each side runs three times, in turns, and you see both times. A line such as `time loading: 700 ms` gives the time of one part, so you see where it goes. When the work is not faster, Mr. Code is told which part takes longest, to look there and not go on with the same idea.
- **`on the GPU`** An NVIDIA card has to be seen working for it. Where there is none, the task stays unproven and you are told, whatever the check says.
- **Approved data** The Design names the data the work reads and never changes. Every file is recorded as the plan's card shows it: its content, its size and who may use it. The work compares it before each step and reads all of it again at the start and at the final proof. When it is not the data you approved, nothing more runs and no model is asked: put it back, or say yes to it as it is now. Mr. Code's file tools never change it, and a new version goes in a file of its own; a command that writes over it is not prevented, and stops the work at the next step. A copy is kept in Mr. Code's own store until the plan closes, so when you say no to a change he offers to put the approved data back, as long as its folder is still the same one; what was there is kept to one side, never deleted. On a disk that can share files (APFS on a Mac; Btrfs, or XFS set up for it, on Linux) the copy takes no room until the data changes. Elsewhere it is a full copy of up to `data_copy_mb`; the plan's card says when none is kept, and why. An unattended run never puts data back by itself.

Both are part of the plan you approve, so Mr. Code runs them without asking again. When the work cannot be seen here, the plan says so under "Not in this plan" as `Not observed:` with the reason, and you read it before you approve. Small edits are not asked for this.

Passing checks do not close a plan by themselves. Mr. Code first tries to break the finished work as a whole: one run goes through all of it, carries on past a failure, names everything that broke, and is shown to you as held or broke. A command that would pass in an empty folder is no try. After the repairs the same run goes again by itself, on the new files. Your advisors, who built nothing, write tests of the finished work: for each requirement, and for what they find missing or wrong. They only suggest: Main decides on them. He runs those he wants in the same go as his own, as they wrote them, uses a command of his own, asks its author, or leaves it out with a reason that you see. One that broke is not his to soften or leave out: he repairs the work, its author withdraws it, or he brings it to you and you decide. No advisor runs anything or opens a card for you; what needs your yes, such as a folder outside the project, they name to Main. A run nobody watches ends as not finished (exit code 5) when one stays open. A test that held is also run in a copy with the files as they were before the work, unless it looks outside the project (an address, your home folder) or those files were not kept, and is shown as failing there, or as showing only that something still works. The plan closes when the whole run, or a try for each requirement, held on the final files, every point of the advisors is settled, and all that was tried held, and the closing report was written; until then it stays open, and `/work` goes on from there.

While a task is open, Mr. Code also watches the tests. A test removed, skipped, cut short or emptied, a case taken out of a table, and an expected result that was rewritten are put back or shown to you before the task counts.

Run `/work <objective>` to start the job, or `/work` to resume it with the same objective. Mr. Code carries the verified progress and the next unmet check into each model turn. Shell and edit approvals still apply. If the model stops advancing a job, Mr. Code tries a different step and leaves the job open if it cannot make progress.

Every model is told that tests are real: no test that passes without running the real code, and no weakening, skipping or deleting a test to make a check pass. When a task's own check passes, Mr. Code compares the project's tests with how they were when the task started (Go, Python, JavaScript/TypeScript, Rust, Java, Ruby): a removed test, a new skip or focus marker, a changed or removed assertion line or a new mock goes back to Main first: he puts it back, or says why it is right and has the check run again. Then your permission settings decide, and the card shows you what changed. These checks look for patterns and cannot tell whether two tests prove the same thing. Accept keeps the tests as they are; Send back returns the task to the model with the finding, and the task is not built. A test moved to another file or split in two is not a loss.

Use `/proof` for the checks and recorded command results. The same records apply across conversations. A passing result only counts for the workspace it verified. A later failure or tracked or unignored change can reopen the job. Use commands that cover the real user workflow, since the score measures the checks you defined.

## Shell shortcuts and approvals

Enter `!command` to run a shell command in the current project. It runs as you, on this computer, with your own environment: no card, no sandbox, and not in the `--sandbox-image`. Esc cancels it. Its output joins the conversation, so the model reads it next; a key it prints is shown by its name, as in [Giving a key](#giving-a-key). A passing check receives workspace credit when the tracked and unignored files match before and after it runs.

Each approval is a numbered list: 1 allows once, 2 allows the same kind of step for this session, 3 always allows it (in every project; a file change in this project), 4 says no and lets you say what to do instead. For a command, 2 and 3 cover its programs ("tail and od commands", "go test commands"), never another subcommand: allowing `git status` never allows `git push`. A step that cannot be undone has an amber border and starts on No. `/rules` lists what you allowed before; pick one to remove it.

## One task from the command line

`mrcode run "task"` (also `-p "task"`) runs one task without opening the window and prints the result; a task that begins with `-` goes after `--` (`mrcode run -- "-foo"`). `@notes.md#1-20` in the task reads those lines in, as in the window, and a key you paste into it is seen by the model only by name. `--json` prints JSON lines (the last is a `result`, a `plan`, a study or design to approve, or `stopped` with the reason and the exit code), `--trusted` lets every step go ahead for that run, commands included outside the sandbox, `-C FOLDER` chooses the project, and `@shot.png` in the task attaches a picture. A headless run never rises above the `auto` permission level by itself: a project saved as `trusted` still runs commands inside the sandbox and stops at a step that would ask, unless you pass `--trusted`. Nothing can ask you there, so a step that needs your answer stops the run and says how to decide it, and work that is new, not fully known or cannot be undone is studied first: the study waits for your yes. With `--trusted` he chooses the plan himself, and the plan waits for your yes. It ends with 0 when it is done, 4 when a study, design or plan waits for your yes (one from an earlier run too), 5 when the plan is not finished and `mrcode -c run "continue"` goes on from there, 2 when a step needed your approval, 3 when it was stopped, and 1 for anything else. A plan is held to the same proof as in the window: with every check passed and no try to break the work, it stays open and the run says so.

## In your code editor

Mr. Code works inside editors that support the Agent Client Protocol, such as Zed and the JetBrains editors. Connect a model once in the terminal first (`mrcode`, then `/connect`). Then add him in the editor: in Zed, Agent Settings → External Agents → Add Custom Agent; in JetBrains, AI Chat → Add Custom Agent. Both open a file for this:

```json
{
  "agent_servers": {
    "Mr. Code": { "type": "custom", "command": "mrcode", "args": ["acp"] }
  }
}
```

If the editor does not find him, give the full path that `which mrcode` prints as the command.

- It is the same Mr. Code: the same rules, limits, team, plans and chats. A chat started in the editor opens in the terminal with `mrcode -r`.
- Everyday steps (a command, a file change, a web page, a tool) are asked in the editor's own way. An editor may be set to approve these by itself; that is the editor's setting.
- A plan, a study, a question and whatever is asked each time (a deletion, a push, work without a design) is written in the chat with numbered choices. Answer with the number; add words after a colon, as in `1: use blue`.
- Lists such as `/model` and `/permissions` come numbered too. `0` closes one.
- A key is never asked for there, because the editor keeps the chat. Give it in the terminal.
- MCP servers the editor gives him work in that chat only and are not saved.
- The phone link stays with the terminal.

## Private files

Put a `.mrcodeignore` file in the project root, in the same syntax as `.gitignore` (`name`, `folder/`, `*.ext`, `/from-root`, `a/**/b`, `!keep`). What it names is never read, listed or searched by the model, is left out of git output, and commands cannot read it: the sandbox denies it on macOS, and on Linux hides the files that are there when the command starts. Git's history is closed the same way: `git show`, `log`, `diff` and `grep` name such a file and print nothing of it. What a copy of the whole repository holds (`git archive`, a clone, a worktree) is not covered: a file that must stay private does not belong in the repository. On a system with no sandbox, the approval for a command says it could read them. `/permissions` → Where Mr. Code can reach lists them. Env files, keys and credential files are always kept from the file tools, with or without the file; a command can read the project's own `.env`, as an app does.

## Settings

The limits on your work are yours. `/settings` lists them with their values and what each does: how many times a task's check may fail before the work moves on, how often a dropped connection is picked up again, how much of a tool result, a file, a command's output or a search is kept, how long a web page, an MCP tool or a hook may take, and more. `/settings` opens them as a list, with the model, permissions, theme and mouse at the top: pick one, then pick a value from the ones offered, or type your own number. Typing `/settings <name> <value>` works too. While work runs you can read them; a number changes once the work is done or stopped. Your choices hold in every project and are kept in `settings.json` in Mr. Code's folder (on a Mac, `~/Library/Application Support/mrcode/`). Where 0 is allowed it means no limit, or "never give up", as the list says. In a run nobody watches (`mrcode run`, a schedule), 0 is 10 tries for a dropped connection and 10 silent minutes, so it cannot hang.

## Images

Paste an image with Ctrl+V, or paste or drop an image file's path (PNG, JPEG, GIF or WebP), or write `@shot.png` (`@"my shot.png"` when the name has a space) in your message: it is attached to your message and shown as `[image: name.png]`. The clipboard is read with what the system already has: osascript on macOS, wl-paste or xclip on Linux, PowerShell on Windows. An image over `image_kb` is made smaller first. When the chosen model cannot read images, Mr. Code says so before sending and opens the model list; your message stays in the prompt. Saved chats keep the image's file, not its bytes. Mr. Code can also open a picture file himself, such as a screenshot a command saved.

## Separate copies

Two windows on one project can work at once without changing the same files: `/worktree` gives a window a separate copy (a git worktree), and it reopens there.

- The copy starts from the project as it is, with changes not yet committed and new files. Ignored files (such as `node_modules` or `.env`) are not in it: install or copy what its checks need.
- It keeps the project's settings: permission, trust, rules, team, servers. Its chats, plan, proof and undo are its own.
- `/worktree back` brings its changes into the project as one step that `/undo` there takes back. A file changed in both places stops it and is named; nothing is merged by itself.
- `/worktree drop` removes the copy and its chats. In the project, `/worktree` lists its copies to open again.
- When another window works in the same folder, the footer says so when Mr. Code opens.
- The project needs git and one commit.

## Schedules

`/schedule add weekdays 09:00 tell me what changed in the project since yesterday` runs a task at set times, also while Mr. Code is closed. The times are `daily HH:MM`, `weekdays HH:MM`, `weekly mon HH:MM` and `hourly`. `/schedule` lists this project's schedules; `/schedule remove <id>` ends one, of any project.

- Each run is a chat of its own in the project (`/sessions`). Its output is kept in `schedules/<id>.log` next to your settings, and `/schedule` shows when each last ran and how it ended.
- It uses the model you saved with `/connect`. A model set only in a terminal (`MR_CODE_…`) is not seen by a scheduled run.
- As with `mrcode run`, a task reads, searches and answers; it changes files only in an approved plan. `/schedule add daily 02:00 continue` works on the project's approved plan.
- It runs at the permission level saved for that project, capped at `auto`: commands stay inside the sandbox and a step that would ask you is not taken. The run stops there and its log names the step.
- `/schedule add trusted daily 02:00 continue` raises one schedule to `trusted`: every step goes ahead, commands run outside the sandbox in your whole account, for that schedule only. The confirmation names `trusted` and `/schedule` marks it.
- A window you open in the project keeps the saved level, including `trusted`; only unattended runs are capped.
- The system's own scheduler starts it: launchd on macOS, a systemd user timer on Linux, Task Scheduler on Windows. Its entry holds only the mrcode program, the schedule's id and, on macOS and Linux, your PATH, never a key. On Linux and Windows it runs while you are signed in.

## A check with no output yet

Esc stops a running check, and stops its program too; a check you stopped is no result and no try. Otherwise Mr. Code waits for his own checks as long as they work: printing, using the processor, or using an NVIDIA graphics card. When one has done none of these for `stuck_check_minutes` (3 at first; 0 = never tell), you are told once how long it has run. The message says when he could not see the graphics card: another maker's card, or a job inside a container. It keeps running; Esc stops it. A check inside a container is judged by its output alone. While it stands still, the model is told so in every message about it, with how to end it; ended, the task is checked again.

## Updates during work

While a plan's work runs, Mr. Code tells the model when you have not heard from it for `update_minutes` (10 at first; 0 = never). The model then says in a sentence or two where the work is and what comes next, and goes on. The Coder on a team is told the same.

## Name shown to providers

Every request to a model provider says it comes from `Mr. Code`, so your provider's logs show the name instead of an unknown app. OpenRouter and OpenAI also get the chat's file name, a time and a random number, so a chat keeps its cache. OpenRouter also gets the app's web address and its category (terminal coding agent), and counts the use in its public app rankings. Nothing about you or your project is added.

## Daily usage note

Once a day, Mr. Code sends one small note so installs can be counted:

- the version, the system and its chip, and a random install number made on your computer;
- no code, no chats, no paths, no names, no keys. The IP address is never kept.

The first start tells you this once and sends nothing; the notes begin with the next start. Turn it off in `/settings` → Daily usage note, or with `MRCODE_TELEMETRY=0`.

## Tips

While Mr. Code works, a line under the work tells you of a helper that fits what he is doing and that you can turn on: errors after edits, a commit for each task, `/schedule`, `/review`, vim typing, `/shortcut`. It comes each time it fits, never in the chat, and not for a helper that is already on. A tip never turns anything on. `/settings` → Tips hides them.

## Shortcuts and vim typing

- `/shortcut ctrl+t /tab new` makes a key that sends its text, as Enter does. `/shortcut ctrl+t` takes it away; `/shortcut` lists them. A key Mr. Code already uses is refused, and he says so. A shortcut uses Ctrl or Alt, or F1 to F12; Ctrl+C always stays the way out.
- In /settings, Typing chooses normal or vim. With vim, Esc in a draft goes to normal mode (NORMAL shows in the footer): `h j k l`, `w b`, `0 $`, `x`, `dd`, `D`, and `i a I A o O` to type again. Esc with an empty box, or while he works, keeps its usual meaning.
- Both are kept for every project.

## A commit for each task

Off until you turn it on in /settings (A commit for each proven task). Then, when a task's check passes, Mr. Code commits that task's own changed files in git, named after the task. What you changed yourself in those files goes with them; your other changes, staged or not, stay as they were. When git cannot commit (no repository, a signing prompt), the step says so and the work goes on.

## Footer

The footer always shows the model, and Esc stop while he works. In /settings, Footer picks the rest: context use, cost (without it the spend is not shown there either), the keys, the git branch and the folder's name. The choice is kept for every project.

## Alerts

When the work finishes or pauses, or something waits for you (an approval, a plan, a question), Mr. Code rings the terminal bell and, while you are in another window, sends a desktop notification through the terminal (OSC 9, or OSC 777 in kitty, foot and rxvt; passed through tmux). It names the project and the chat. `/alerts` chooses both (the default), desktop, bell or off, kept for every project.

## Spending

The footer shows what this chat has spent on models: the cost the provider reports, or an estimate from the model's listed price, marked "est". Every call is counted: the main model, the Coder, the advisor, chat naming and summaries. `/settings` offers `spend_limit_chat` and `spend_limit_plan` in dollars (0 is no limit, the default). `/status`, `/usage` and `/state` open one card above the input, a tab each (←/→ switch, Esc closes), never in the chat. Usage shows what each model cost in this chat and how full the context is, as meters. When a limit is set and the tasks left would not fit it, going by what the finished ones cost, the work pauses once and asks before it goes on; an unattended run goes on until the limit itself.

`spend_notice` ($10 unless you change it) tells you each time a chat passes another such amount. It is only a message: the work goes on. 0 turns it off.

With a limit set, the footer shows the spend against it, for example `$1.20 / $5.00`, and you are told once when a chat or a plan passes 70% and 85% of it (only told: the work goes on); when it is reached the work pauses before the next model call and a list offers a higher limit, no limit, or stopping there. The limit covers everyone who works on the chat. When several work at once and the limit is near, their calls take turns, so it is passed by one call at most, judged by the dearest call so far.

## Choices are lists

Every command that offers a choice opens a list when you type it alone, the same way the model list works: arrows move, typing narrows it, Enter picks, Esc goes back. This holds for `/settings`, `/permissions`, `/rules`, `/theme`, `/mouse`, `/activity`, `/mode`, `/trust`, `/memory`, `/rewind`, `/undo`, `/redo`, `/instructions` and `/update`. What removes or restores something from a list asks Yes or No first; `/mcp remove <name>` and `/schedule remove <id>`, typed with their name, act at once.

With `NO_COLOR` set in your terminal, Mr. Code draws no color; the marks, the words, bold text and the cursor stay.

Permissions are a list too (`/permissions`): ask each time; allow file changes; allow everything that can be undone (the table above says what still asks); or trusted, where every step goes ahead and commands run outside the sandbox. Shift+Tab steps through them. At every level your "never allow" rules refuse, and what you allowed always, or for the session, goes ahead. The level you choose is where every project starts that has no level of its own, the home folder included; a project where you chose one keeps it, and a change in another project never changes it. In an approval, besides "allow once" and "always allow", "allow for this session" holds until Mr. Code closes and is never saved. To decide a command before the work asks, open `/permissions` → Commands: each listed command (git, npm, pnpm, yarn, pip, pytest, go, cargo, make, docker and the usual file commands) shows what Mr. Code does now, and picking it offers ask each time, always allow, or never allow. Type a command that is not listed to add it. A command that cannot be undone, such as `rm` or `git push`, is marked when you allow it always.

`mrcode --sandbox-image IMAGE` (also `--sandbox-image=IMAGE`) runs the model's commands and a plan's checks in a Linux Docker image that is already on this computer; on Windows it needs Docker Desktop. Only the project is mounted, git's hooks and settings and the rules files are read-only there, the files `.mrcodeignore` names are hidden, and there is no network: a command that asks for the network is refused, so a check that downloads something needs the image to hold it already. If Docker is not available, the command does not run.

## Hooks

Put scripts in `.mrcode/hooks/` in a trusted project: `sh` scripts on macOS and Linux, PowerShell on Windows. Hooks run as they were when you trusted the project: one added or changed later does not run until you trust the project again with `/trust`, and Mr. Code tells you so. A changed or removed `before` hook stops every step until then.

- `before`: before every step that asks for approval (commands, edits, web pages, MCP calls). A non-zero exit stops the step, and what it printed is shown.
- `after`: after every step, with its result (a command's output).
- `start`: when Mr. Code opens the project. What it prints is shown, and the model reads it.
- `message`: before each of your messages is sent, also one typed while he works and the task of `mrcode run`. A non-zero exit stops it and puts it back in the box; what it prints goes with the message. The box waits for it, up to `hook_seconds`.
- `summary`: when the conversation is summarized.
- `stop`: when a turn ends, with how it ended and the last reply.

Each gets JSON on stdin with `hook`, `action`, `detail`, `output` and `project`, the moment in `MRCODE_HOOK` and the action in `MRCODE_ACTION`. `hook_seconds` in /settings is how long one may run.

## Notes for a project

`/memory add <note>` saves a note in the record of the project's `MRCODE.md`. The model reads your notes every turn. `/memory` shows them.

## Plugins

`/plugins` adds plugin marketplaces and installs plugins in the format Claude Code uses, so the marketplaces and plugins already published for it work here. "Known marketplaces…" offers those of Anthropic (its official plugins, its office plugins and its skills), Cloudflare, Google Gemini, Hugging Face, Microsoft, NVIDIA and Stripe, one press each. They are made by others; nothing is fetched before you pick one. For any other, pick "Add a marketplace…" and give a GitHub `owner/repo` (optionally `#branch`), any git URL, a folder on this computer, or an `https://` link to a `marketplace.json`. The plugins themselves come through git, which may take up to 10 minutes. Its plugins are then a list: pick one to install it. A repository with no marketplace file is read as one plugin, so a repository of skills can be added the same way.

git runs with your own sign-in, as it does in your terminal: a private repository works once git can reach it (for GitHub, `gh auth login` and then `gh auth setup-git`, or an SSH key). Mr. Code never asks for a password itself.

From a plugin Mr. Code uses its skills (they join `/skills` and the list the model reads) and its MCP servers (they appear in `/mcp`, and connect only when you pick one, or Mr. Code connects one the work needs). When a plugin also has commands, agents, hooks or language servers, the install says so: Mr. Code does not run those. When it brings skills, it also shows the skill check: "Looks fine", "Not all read" with the files it could not read, or "Be careful" with the line it means, such as one that runs a program straight from the internet, reads your keys, or tells the model to hide something from you. The files are read on this computer only, and nothing in them is run. It stops nothing and does not promise a skill is safe: whether to keep it is yours. The same check runs when a plugin is updated or a skill is copied in, and shows for each skill in `/skills`. In `/plugins`, an installed plugin can be removed, and a marketplace can be updated (its listing and the plugins installed from it are fetched again) or removed with its plugins. Plugins are kept in Mr. Code's own folder, `~/.mrcode/plugins`, and hold for every project.

## Skills and MCP

Mr. Code keeps his own setup in `~/.mrcode`, in the shapes other agents use, so what a server's or a skill's page gives fits as it is:

- `~/.mrcode/mcp.json`: his MCP servers, as `{"mcpServers": {"name": {"type": "http", "url": "…", "headers": {…}}}}`, or `"command"` and `"args"` for a program. You can edit it by hand. A key is written as `${NAME}` and read from the credential store or your environment; a key you write into the file itself is moved to the credential store when Mr. Code reads it, and `${NAME}` takes its place.
- `~/.mrcode/skills/`: the skills you give him, one folder with a `SKILL.md` each. He also reads `~/.agents/skills`, the folder agents share.
- `~/.mrcode/skills/mr-code/`: the skills that come with him. `about-mr-code` is this guide, which he opens to answer about himself; `app-design` is how he designs screens: brand, navigation, Arabic and right to left, and looking at the result. To change one, copy its folder one level up: yours wins. A change made inside `mr-code` holds until a new version brings other skills; the folder is then set aside beside it, with `.changed-` and the date in its name.
- `~/.mrcode/plugins/`: his plugins.
- In a project: `.mrcode/mcp.json` and `.mrcode/skills/` for that project only (and its `.agents/skills` and `skills` folders).

Skills that other agents keep (Claude Code, Codex, Cursor, Gemini CLI, OpenCode, Hermes and others, their plugins included) are read where they are, after Mr. Code's own; a project's only once you trust it. A skill written for another agent is loaded with its real folder, so its scripts and files can be opened, and with what the names it uses are called in Mr. Code. `/skills` can also copy them into his own folder, so they stay when that agent goes. Other agents' MCP servers hold keys, so those stay theirs until you pick them in `/mcp`, under "Bring in from other agents": a server goes into his `mcp.json` with its keys in the credential store.

Open `/skills` for Mr. Code's skills: first those that come with him, the project's and yours, then the others by subject, each saying where it comes from; typing searches all of them. A subject is what the marketplace gives the plugin, or is read from the skill's own description. In `/skills`, `/plugins` and `/mcp` a green ● is connected or on, ◆ is installed or saved, ○ is not connected yet. Pick a skill to turn it on for the session or read it. A skill can name files beside its `SKILL.md` (scripts, references); the model reads them through the same skill. The model also finds skills itself. Each turn it gets a short list: those that come with him, the project's, yours, and those named after a package the project uses (up to the `skills_kb` setting, or all of them when they fit). One search looks through everything: skills, connected tools, servers not connected yet, commands and this guide, the best match first. The Coder and the advisors are each told of their own tools and limits, not of the main model's. It also names a server in another agent's settings that fits, for you to bring in. To add a skill from [NVIDIA](https://github.com/NVIDIA/skills) or another GitHub repository, place its whole folder, including `SKILL.md` and any supporting files, under `~/.mrcode/skills/` (or the project's `.mrcode/skills/`, or a `.agents/skills/` folder). Open `/skills` again to see it. Use `project` for a root `skills.md` file and `/skills off` to clear the active skill.

Open `/mcp` for Mr. Code's servers, his plugins' servers, known servers, and the bring-in list of other agents' servers (Codex, Claude Code, Cursor, VS Code, Copilot CLI, OpenCode). If `mcp.json` cannot be read, `/mcp` says why at the top, and so does the note the model gets. Each server not connected yet says what connecting it takes on this computer: a sign-in in your browser, a key and the name of the setting it is read from (and whether that setting is there yet), or a program and whether it is installed. A failed connect says the same, so you know the next step. Pick a server to connect it, sign in, see its tools (each on or off), resources and prompts, or disconnect it. The list also starts a search of the MCP Registry and adds a server you run yourself. Discovery only reads configuration.

Mr. Code knows the same list: every server, connected or not, where it comes from, and the plugins installed. He sets them up himself when the work needs it: he connects a server from his list, adds a new one from what its page gives, or installs a plugin from a marketplace you added. Your permission level decides whether a card asks first, as for his other steps; a key is still asked of you in the box that shows only dots, and a sign-in opens in your browser. Other agents' servers stay theirs: he points you to "Bring in from other agents".

A connected server's own instructions reach Main and the Coder, and both are told to use its tools before typing the same thing in the shell.

You can browse and inspect skills and servers while the model is working. A skill you activate during a turn is available from the next turn; a server you connect is there from the next step.

- `/mcp add`, or `/mcp` alone, takes what a server's page gives, for any agent: its address (`/mcp https://mcp.runpod.io/` or `/mcp add runpod https://mcp.runpod.io/`), its settings block (`/mcp add stitch {"url": …, "headers": {…}}`), or the line it gives for another agent (`claude mcp add …`, `codex mcp add …`). A key written in its settings or headers goes to this computer's credential store and is taken out of what Mr. Code keeps of the line (a key written among a program's own arguments is kept with the program, so give it as a setting instead); a key it needs and does not have is asked for once, in a box that shows only dots. The server is in `mcp.json` before it connects, so a sign-in in your browser always has it to come back to.
- The same from a terminal or a script: `mrcode mcp add <name> <address>`, `mrcode mcp add <name> -- <program> [args…]`, `mrcode mcp list`, `mrcode mcp remove <name>`.
- A server is Mr. Code's own once connected: his list keeps its address or program and the names of its keys, the credential store keeps the keys, and it no longer depends on the other agent's settings it was found in (a plugin's server stays with its plugin, a project's with its project).
- `/mcp connect docs https://example.com/mcp DOCS_MCP_TOKEN` connects to a Streamable HTTP server. Set the token in that environment variable first, or omit the variable for a server without authentication.
- `/mcp stdio tools ["my-mcp-server","--flag"]` starts a local server. The command must already be installed. Commands and arguments are saved with the profile, so put credentials in your environment instead of the argument array, and name each one the server needs in its `env` (`"GITHUB_TOKEN": "${GITHUB_TOKEN}"`): a local server gets your environment without keys and tokens, and only the ones you name reach it.
- `/mcp connect docs` connects a discovered server, a preset, or a saved profile. For a discovered remote server that needs credentials, `/mcp auth docs DOCS_MCP_TOKEN` connects using the token you supply for Mr. Code. Other apps' sign-ins remain separate.
- A server defined in the project's own config (such as `.mcp.json`) that runs a program or takes settings shows them first; `/mcp trust <name>` starts it and remembers it for this project. Settings written as `${NAME}` are filled from your environment when the server starts and are never copied into Mr. Code's files.
- `/mcp search <words>` searches the public MCP Registry (the official catalog of MCP servers) and lists what it finds in the MCP panel; `/mcp add <registry name>` connects one. A remote server is used when there is one; otherwise its package runs through `npx`, `uvx` or `docker`, with the settings it needs read from your environment.
- A remote server that needs you to sign in opens its sign-in page in your browser. The sign-in waits on this computer's own callback port, held from the moment the redirect is made until the answer arrives, and only the page Mr. Code opened can finish it. The sign-in is kept in the system credential store and renewed, so it does not ask again. `/mcp auth <name> <TOKEN_ENV>` uses a token instead.
- More than one account at the same service: `/mcp account docs work` signs in to a second one, under a name you give it, and uses it in this project only. Other projects keep theirs. `/mcp account docs` lists the accounts and which one is used here; `/mcp signout docs` forgets the one in use on this computer.
- `/mcp presets` lists known servers you can connect by name: github (set `GITHUB_TOKEN`), context7, playwright, memory and sequential-thinking. The local ones run through `npx`, so Node.js must be installed. Their versions are fixed in each release of Mr. Code; one you connected before keeps the version you approved until you remove it and connect it again.
- A server you connected starts in every project and in the home folder, each time Mr. Code opens. `/mcp here docs` keeps it to this project, and to others only once you connect it there; `/mcp everywhere docs` undoes that.
- `/mcp disconnect docs` closes one and keeps it off in this project until you connect it again. `/mcp remove docs` takes it out of your list with its kept key. A tool you turn off stays off after a restart.
- Mr. Code tells the model which servers are connected, with their tools, and which did not connect and why, at the start of a conversation and again when that changes, so it uses what it has and tells you what one needs.
- A server that runs on this computer runs outside the sandbox, as in other agents: it is a program you chose to install.
- `/mcp resources <server>` lists what a server offers to read, and `/mcp read <server> <address>` shows one.
- `/mcp prompt <server> <prompt> [key=value...]` sends a server's prompt to the model as your message.

Mr. Code gives the connected server's tools to the main model and the Coder, in conversation, planning and work (the side chat, `/review` and advisors only read, so they do not get them), lets the model read the server's resources, and asks before sending anything to a server, below trusted: at trusted it goes ahead. On that card, "this session" or "always" covers that one tool of that server, whatever it is given; each other tool asks the first time. MCP auth values provided through the environment are omitted from the profile. The integration supports MCP tools over stdio or Streamable HTTP. When a local server fails to start, the last thing it printed is shown with the error.

## Seeing the app it builds

Mr. Code opens the app, uses it and looks at the picture: while building a screen, and again at the end, before it says the work is finished. It clicks, types and scrolls like a person, at computer or phone size, and reads the errors the page reports.

- It uses Chrome, Chromium, Edge or Brave from this computer, in a private window you do not see, with an empty profile. Your own screen, browser and logins are never touched.
- It opens only addresses on this computer and the project's own pages; a website opens in the browser below. You approve the app's address once, for the session or for the project; the command that starts the app asks like any other command, and is stopped after the look.
- Each picture is kept with the chat, and its path is shown under the step. The model must be able to read pictures; one that cannot still gets the words and the errors.
- A phone app is seen through its web version. A real phone or a simulator is not opened, and the report says so.

## His own browser

Ask for anything on a website, in plain words, and Mr. Code opens it in a browser window of its own that you can see. It clicks, types, chooses from lists, drags, uploads a file of the project, scrolls and reads, follows a link into a new tab, and the window stays open between its steps.

- It uses Chrome, Edge, Brave or Chromium from this computer, with one profile of its own for every project. When a site needs you to sign in, pay or prove you are human, you do it in that window and Mr. Code goes on after you. The sign-in is kept for every project and the next time; commands in the sandbox cannot read it (trusted commands, your own `!` commands and commands on a system with no sandbox can). A second Mr. Code window opened beside it gets a browser of its own, with its own sign-ins.
- Reading a page asks as the web does. Clicking and typing asks for that website, and "this session" or "always" covers it from then on.
- Neither this browser nor `web_fetch` reaches this computer, a private network or an address that hands out a cloud machine's keys: the connection is refused wherever a redirect or a new DNS answer leads.
- When a page asks "Are you sure?", Mr. Code answers Cancel and tells you, unless yes was part of the steps on the card.
- Over a connection with no screen, the browser runs without a window.

## Your own browser

When the work needs a site where you are already signed in, Mr. Code can work in your own Chrome (144 or newer), or in Edge, Brave or Chromium of the same age, in a new tab or in one you name.

- The first time in a session that Mr. Code goes into your browser without his extension, he offers it. Say yes and he puts it in a folder and opens the browser's extensions page. There, switch on **Developer mode**, press **Load unpacked** and choose that folder.
- With the **Mr. Code extension** added to the browser, Mr. Code comes in under his own name. The browser's bar names him, the tabs he opens sit in his own cyan **Mr. Code** group, and the browser asks nothing more. Press **Cancel** on that bar and he lets go of your browser at once. He asks you before he uses it again.
- Without the extension, you switch it on once: Mr. Code opens `chrome://inspect/#remote-debugging`, and you tick **Allow remote debugging for this browser instance**. The browser then asks you each time Mr. Code comes in.
- Each website asks you at every level below trusted, until you answer "this session" or "always" for it.

## This computer

Mr. Code can see your screen and use any app with the mouse and the keyboard. It asks first at every level below trusted; "this session" or "always" covers the next times. It gets a picture of the screen, and the buttons, fields and texts of the app in front as words, so a model that reads no pictures can work too. An app that draws its own pictures, such as a game, needs a model that reads them. The picture goes to your model with everything that is open on the screen, so close what it should not see. What a password field holds is never read. A website is read in full by the browser above, not here.

With more than one screen, it looks at the main one, and at another when the work needs it.

**Keep an app from it:** `/permissions` → Apps lists the open apps. One you pick is never opened, read or used, in any project, whatever else you allowed. It can still appear in a picture while it is open on the screen.

- **macOS** asks you once to allow your terminal app under System Settings → Privacy & Security → Screen Recording and Accessibility.
- **Windows** needs nothing more.
- **Linux, X11:** needs `xdotool`, `xwininfo`, `xmodmap` and `scrot`.
- **Linux, GNOME and KDE on Wayland:** the desktop asks you in a window of its own which screen to share and whether to allow the mouse and keyboard; that leave ends when Mr. Code closes. These desktops do not say which window lies under the mouse, so Mr. Code presses buttons by their words, and uses the mouse only when the app fills the screen. GNOME with an English keyboard dropped Arabic letters when this was tested, so there Mr. Code does not type Arabic, accents or emoji into apps yet, and says so. KDE has not been tried yet.
- **Linux, Sway:** needs `grim` and `wtype`. Other small Wayland desktops have no way in yet, and Mr. Code says so.
- The words come from the same channel screen readers use; on Linux that is `at-spi2-core`, which most desktops have, and its switch for screen readers stays on afterwards.
- It never uses a terminal window, where you answer its cards, nor the system's own password and permission questions. Esc in Mr. Code stops it.
- Your yes here is a wide one: what it does inside an app is outside the sandbox, the "never allow" rules for commands and `/undo`.

Other tools can still be added through `/mcp`, and the pictures they return reach the model too.

## All commands

Type `/` to see them as a list; typing narrows it. A command that offers a choice opens a list when typed alone.

| Command | What it does |
|---|---|
| `/state` | Card: where this project stands, its commit, changes and progress |
| `/start` | Where you are and the one next step: model, plan, work |
| `/stop` | Stop the work or the turn that is running |
| `/open` | Show a long paste that was folded into one line |
| `/help` | Show commands and keyboard shortcuts |
| `/todo` | Show the task list |
| `/clear` | Start a new conversation |
| `/new` | Start a fresh session here, or a new project: /new <folder> |
| `/compact` | Summarize the conversation now; add words to say what to keep |
| `/sessions` | Your chats, in every project: open one or remove it; /sessions latest opens the last |
| `/connect` | Set up a model provider or custom endpoint |
| `/remember` | Keep the current key for every project (done on connect) |
| `/status` | Card: the connection, models and installed version |
| `/usage` | Card: what each model cost and the tokens used |
| `/context` | The workspace, the model, and what each MCP server and skill takes |
| `/project` | Open another project you worked on, or any folder |
| `/permissions` | Choose what Mr. Code may do without asking in this project |
| `/trust` | Use this project's own rules files, hooks and skills, or not |
| `/model` | Browse provider models or set a review model |
| `/update` | Check for an update and install it while you work |
| `/restart` | Open Mr. Code again, on the installed version, with this chat |
| `/lock` | Lock the project blueprint |
| `/unlock` | Unlock the project blueprint |
| `/close` | Close a plan whose checks all passed: once you judged what Mr. Code cannot check, or to leave an agreed change out |
| `/diff` | Show the current changes, new files too |
| `/undo` | See the latest step that changed files and undo it |
| `/redo` | See the latest undone step and redo it |
| `/rewind` | Rewind the chat, undo the last step, or clear the undo history |
| `/doctor` | What needs mending here and how, then the facts |
| `/instructions` | See your instruction files, clean them up or remove one |
| `/proof` | Show recorded command outcomes for this workspace |
| `/plan` | Draft a plan with acceptance checks before building |
| `/work` | Start or continue the work on the approved plan; /work <message> tells him something first |
| `/advisor` | Add, swap or remove an advisor: they read the whole at the start and at the end |
| `/orchestra` | Choose the Coder model that makes the edits, or let Main make them |
| `/specialist` | Assign a read-only model to a named specialty |
| `/backup` | Models that go on when one runs out, at any provider, in your order |
| `/team` | Show or choose the team: Main alone, with a Coder, advisors, specialists |
| `/helper` | Run one request with another model as Main: /helper <model-id> <task> |
| `/tab` | Tabs: switch, open a new one, or close this one |
| `/discuss` | Discuss or investigate without editing the project |
| `/mode` | Choose Guided or Developer mode |
| `/review` | Ask the model to review the diff with read-only tools |
| `/security-review` | Review the changes for security holes only, or the whole project: /security-review all |
| `/hooks` | This project's hooks: each moment, whether it is set, and how to add one |
| `/fresh` | Start a fresh context with a note: yours, or the one Mr. Code asked with |
| `/handoff` | Export a portable session with its blueprint and command evidence |
| `/import` | What other agents left here; /import chats brings their chats in, /import <file> a handoff |
| `/skills` | See the skills, read one, turn one on, or bring in other agents' |
| `/mcp` | Your MCP servers: add one from its page, connect, see tools, bring in other agents' |
| `/shells` | Commands in the background: read one, type a line into it, or stop it |
| `/windows` | Every open Mr. Code window: its project, its chat and what he is doing |
| `/shortcut` | Your own keys: /shortcut ctrl+t /tab new; /shortcut ctrl+t takes it away |
| `/worktree` | A separate copy of the project for this window; /worktree back brings its changes in |
| `/schedule` | Run a task at set times, also while Mr. Code is closed: /schedule add daily 02:00 continue |
| `/plugins` | Add plugin marketplaces and install plugins: skills and MCP servers |
| `/btw` | Talk beside the work, which goes on; send it to the work if you want |
| `/goal` | Plan toward a goal, or work on the open plan toward it, until its checks pass |
| `/tui` | Toggle fullscreen or scrollback mode |
| `/alerts` | Choose how Mr. Code tells you that work finished or needs you |
| `/mouse` | Mouse on or off: scrolling, clicking rows, selecting text |
| `/activity` | How much of each step you see: compact, normal, or full (verbose: each step with its output). Only the screen changes |
| `/theme` | Choose the colors, background included |
| `/rules` | See or remove what you allowed before |
| `/fork` | Create a new session from the current conversation |
| `/rename` | Rename the current session |
| `/memory` | Your notes for this project, read by the model every turn |
| `/settings` | Model, permissions, theme, and every limit, wait and size |
| `/copy` | Copy the last reply |
| `/export` | Save this chat as a Markdown file: /export, or /export <file> |
| `/recap` | A few lines on this chat: asked, decided, done, still open (in a side card) |
| `/init` | Read the project and keep how to install, build, test and run it in MRCODE.md |
| `/effort` | How hard the models think in this project. After you pick a model, its own levels are offered, as its provider lists them; /effort <level> or /effort default also sets it |
| `/route` | Which company serves the model on OpenRouter: /route fastest, cheapest, quickest or balanced |
| `/loop` | Send a message again and again while Mr. Code is open: /loop 10m <message>, /loop stop |
| `/add-dir` | Let Mr. Code read another folder without asking: /add-dir <folder>, /add-dir remove <folder> |
| `/changelog` | What is new in the latest releases |
| `/remote-control` | Phone remote: your Mr. Code session on your phone. Shows a QR to scan; /remote-control pair adds another phone; off and unlink end it |
| `/quit` | Exit Mr. Code |

Also: `/auto` is `/permissions`, `/cancel` is `/stop`, `/config` is `/settings`, `/exit` is `/quit`, `/judge` is `/advisor`, `/mcps` is `/mcp`, `/models` is `/model`, `/plugin` is `/plugins`, `/providers` is `/model`, `/reset` is `/clear`, `/resume` is `/sessions`, `/schedules` is `/schedule`, `/shell` is `/shells`, `/shortcuts` is `/shortcut`, `/skill` is `/skills`, `/tabs` is `/tab`, `/tasks` is `/todo`, `/worktrees` is `/worktree`.

## All settings

`/settings` lists these; pick one, then pick a value.

| Setting | Starts at | What it sets |
|---|---|---|
| `tries_per_task` | 0 (never set aside) | times a task's check may fail before the work moves on to the other tasks; the final proof opens it again |
| `context_tokens` | 0 (as much as the provider says the model holds) | conversation size before it is summarized: less than the model holds, or the size of a model whose provider names none, such as a server that cuts a long conversation without saying so (Ollama) |
| `max_output_tokens` | 0 (as long as the model can) | longest reply asked for, in tokens |
| `parallel_tasks` | 3; 0 = one at a time | tasks Coders may build at once, when they need nothing from each other and change different files; each is still checked alone, one after another |
| `same_step_pause` | 3; 0 = never pause | times the same failing step may come back in a row, with nothing changing, before Mr. Code is told to take another way; twice as many, or this many of the same problem in his replies, and the work pauses and asks you |
| `self_turns` | 3; 0 = no limit | turns in a row Mr. Code starts by himself for commands that ended in the background, before the next one waits for you |
| `background_minutes` | 1; 0 = never by itself | minutes a command may hold the conversation before it goes on in the background |
| `mcp_tools` | 0 (no limit) | tools one MCP server may bring |
| `idle_steps` | 25; 0 = never tell | steps in a row that change no file before Main is told and decides; nothing is stopped |
| `network_retries` | 0 (keep trying until Esc) | times a dropped connection, an empty reply or a busy provider is tried again before the turn stops (in mrcode run, 0 means 10) |
| `silence_minutes` | 0 (wait as long as it takes) | minutes a provider may send nothing at all, not even a keep-alive, before the reply is asked for again (in mrcode run, 0 means 10) |
| `tool_result_kb` | 0 (as much as the model has room for) | most of one tool result kept in the conversation; the whole result is saved to a file the model can read |
| `read_kb` | 0 (as much as the model has room for) | most of a file one read returns; a longer file is read in parts |
| `file_kb` | 4096 | largest picture a read opens and largest file a search looks in; a longer text is read in parts |
| `edit_kb` | 2048 | largest file an edit rewrites |
| `command_output_kb` | 0 (as much as the model has room for) | how much of a command's output is kept |
| `check_output_kb` | 0 (up to 16 KB) | how much of a failed check's output the model is shown |
| `update_minutes` | 10; 0 = never remind | during work, remind the model when the owner has not heard from it this long |
| `list_shown` | 400 | paths a listing shows before it groups the rest by folder |
| `search_matches` | 0 (as much as the model has room for) | matches one search returns |
| `search_kb` | 0 (as much as the model has room for) | size of one search result |
| `web_kb` | 1024 | most of a web page one fetch returns |
| `web_seconds` | 30; 0 = no limit | wait for a web page |
| `lsp_seconds` | 60; 0 = no limit | wait for a language server's answer |
| `stuck_check_minutes` | 3; 0 = never tell | tell the owner when a check has printed nothing and used no processor this long; it keeps running |
| `edit_check_seconds` | 3; 0 = do not ask | after an edit, wait for the language server's errors in the file |
| `checkpoint_days` | 7; 0 = keep every step | days undo keeps a step that changed files |
| `checkpoint_file_mb` | 20; 0 = no limit | largest file undo keeps; a bigger one is named in the undo preview |
| `data_copy_mb` | 1024; 0 = keep no copy | most a copy of a plan's approved data may take where the disk cannot share it with the data itself; a shared copy takes no room |
| `server_tools_kb` | 16; 0 = always search | most of the connected servers' tools told in full with every message; past it Mr. Code searches them and calls what is found |
| `mcp_connect_seconds` | 15; 0 = no limit | wait for an MCP server to connect |
| `mcp_tool_seconds` | 600; 0 = no limit | wait for one MCP tool call |
| `mcp_result_kb` | 0 (as much as the model has room for) | most of one MCP result kept |
| `hook_seconds` | 10; 0 = no limit | wait for one hook |
| `notes_kb` | 16 | most of your /memory notes sent each turn (the newest are kept) |
| `instructions_kb` | 128 | most of your INSTRUCTIONS.md, a blueprint file or a skill read at once |
| `diff_kb` | 256 | most of the project diff shown at once |
| `log_mb` | 4 | size of mrcode.log before it rolls over |
| `paste_fold_lines` | 8; 0 = never fold | a paste that takes this many lines in the box shows as one row (/open shows it); the model always gets it whole |
| `thinking_lines` | 3; 0 = fold it all into one line | lines of the model's thinking, and of each command and change, that stay on screen when it is done; while it goes on you see as much as your window has room for |
| `image_kb` | 2048; 0 = send every image as it is | largest image sent; a bigger one is made smaller first |
| `spend_notice` | 10; 0 = never tell me | dollars: each time a chat passes another such amount Mr. Code tells you, and the work goes on |
| `spend_limit_chat` | 0 (no limit) | dollars one chat may spend on models (every call: main model, Coder, advisor, naming, summaries) before the work pauses and asks |
| `spend_limit_plan` | 0 (no limit) | dollars one plan's work may spend on models before it pauses and asks |
| `skills_kb` | 8; 0 = list every skill | most of the skills list sent each turn, one line a skill: Mr. Code's own, the project's, yours and the 8 that fit it best; the rest are counted and found with search |
