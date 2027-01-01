# What changed

Every version of Mr. Code, newest first. Earlier versions are on the [releases page](https://github.com/CULTUREYES-stack/mr-code/releases).

## Unreleased

**Fixed**
- `mrcode --help` now prints every command and flag from the same table the parser reads, so `--chat`, `--self-check`, `--scheduled`, `--sandbox-image` and the rest can no longer be missing from it; `--sandbox-image IMAGE` works with a space as well as `=IMAGE`. The internal `nod-daemon` mode stays hidden.
- Each installer (macOS/Linux script, Windows script, npm and `/update`) now checks the release's `checksums.txt` against a trust anchor from the repository before unpacking anything: an RSA-SHA256 signature verified with `scripts/release-cert.pem`, or when a release has no signature, the `checksums.txt` hash pinned in `scripts/checksums.pin`. A tampered archive or checksums file is rejected before extraction.
- Unattended runs (`mrcode run` and schedules) no longer inherit a project saved as `trusted`: they run at most at `auto`, commands inside the sandbox, and stop at a step that would ask. `--trusted` raises one headless run, `/schedule add trusted …` raises one schedule, and a window keeps the saved level. Docs and schedule messages say so.
- On a Mac, messages of the system no longer print over the screen while commands run.
- While several searches or other steps run at once, the header no longer says that the model does not respond.
- A correction to a plan, a study or a design with one line that does not fit no longer comes back whole: what fits goes in the card, and only the lines that do not fit come back with their reason. Later corrections are made in the plan you see, never in one that was refused.
- Mr. Code's own check that stands still is told as standing still in every message while it does, with how to end it and that the task is checked again after that. Before, only the first message said so and the next one said the check was running, so the work waited on.
- MCP sign-in holds its callback port from choosing the redirect until the answer arrives, on one listener; another program taking the port can no longer make the sign-in fail.
- `web_fetch` and Mr. Code's browser no longer reach this computer, a private network or a cloud machine's key address at any port: the same address policy refuses the connection at the dialer, after a redirect or a new DNS answer too.
- `mrcode run` now prepares the task the same way as a message in the window: `@file#lines` references are read in, and a key pasted into the task is shown to the model only by name. A task that begins with `-` is given after `--` (`mrcode run -- "-foo"`).
- A command or check in a copy can no longer change the project: linked build folders such as `node_modules` stay the project's, so an install step like `npm ci` cannot empty them. The final proof now uses what it built in the same copy, cut down to what ships and the packages built there, so a product that needs those packages starts.

**To know**
- Env files are kept from the file tools, while a command inside the sandbox can read the project's own `.env` files, as apps and their tests load it; a command cannot change them, and a key a command prints is shown by name.

## 1.8.0

**New**
- Skills are checked as they come in: "Looks fine", "Not all read", or "Be careful" with the exact line and what it does. It is read on your computer, stops nothing, and shows for each skill in `/skills`.
- A connected service can have more than one account. `/mcp account <name> work` uses another one in this project, and the others keep theirs. The list shows which is in use, and `/mcp signout <name>` signs out. A sign-in the service no longer accepts is asked for again; before, only removing the server helped.
- A new version shows on the start screen, once in an open chat, and in every new session, with how to install it. `/update later` puts it off until the next one.
- Alibaba Cloud Model Studio is a provider of its own: `/connect alibaba`, with only your key. Its prices and context sizes show, also for a workspace's own address connected before. An address in mainland China shows its prices in yuan, which are not counted in the dollar total.
- `/plugins` offers the marketplaces of Anthropic, Cloudflare, Google Gemini, Hugging Face, Microsoft, NVIDIA and Stripe from the start, one press each. Nothing is fetched before you pick one.

**Better**
- When the final check opens a task again, the one who repairs it is told what was found, also after a restart.
- On Linux, a command runs in the same shell as the checks: Bash, where `sh` lacks `pipefail`.
- **The study and the plan are two things.** A study is research. Your yes keeps it as a document in the project (`.mrcode/studies`), and cancelling a plan never touches it. What the work is held to are the plan's requirements.
- **Each build has a blueprint of its own.** Once it is proven, it is closed and nothing follows it any more.
- **One plan at a time.** Something new while a plan is open is studied and chosen like any work. A full plan and a fix both go into the open plan, and what is built stays; open leaves it as it is. When the plan is proven first, the idea becomes a new build. Before, the choice was refused as long as any plan was open.
- An edit goes in when only spaces at the end of a line differ, in a file and in a plan. One that does not fit is told at which line it stops fitting.
- The Coder has the same git, app and browser tools as Main.
- Closing the window also ends the commands Mr. Code started.
- A project rule quoted rightly is no longer refused for a wrong line number.
- `/security-review all` asks for the whole project, and for what was read, only searched, and not looked at.
- `/doctor` begins with what needs mending and how. Typed as `mrcode doctor`, it no longer says that no model is connected when one is.
- In an editor, a message is answered in its own turn while a plan waits, and a chat opened again shows the plan that waits.
- What Main asks an advisor no longer stands under the advisor's name.
- Setting one thing aside leaves the others that wait. Before, `/plan skip` also threw away a waiting change to the open plan without naming it.
- `/unlock` with no plan open says so. Before, it said a plan was filed.
- Whatever you answer on a card or drop with `/plan` waits while another window is at work on the project, and nothing says it is done when it is not.
- The card of a waiting plan keeps its own facts, such as "Cannot be undone". Before, judging anything else meanwhile replaced them. Two chats that each have a first plan waiting never show each other's.
- `/plan cancel` also ends a study under way, and `/plan skip` leads from "no plan" to a full plan. Before, both could say there was nothing to do.
- `/unlock` and `/close` say when a change still waiting is filed with the plan.
- Mr. Code can suggest `/plan cancel` and `/plan skip` himself. He names what goes and why, and only your yes does it.
- The plan of a fix is asked what must stay as it is, shown on its card too, and for a check that proves that as well.
- An estimated cost counts what the provider still remembers at its own, lower price, where the provider names one, and a long request at the price of its length. Before, all of it counted as new, so long chats looked much dearer than they were.
- The provider list begins with the makers and clouds; the services that pass requests on stand last.
- **One handover, one check.** The Coder reports once to Main, with a step of its own that ends its part, whichever model it is. Main reads the work, then its check runs once: a check that passes without the work is told there, and a finished task right before or after it is looked at again only when files changed. The whole is checked together at the end.
- **Working alone is one path.** With no Coder, Main builds the plan himself, one task at a time. He hands nothing over and brings in no other model; before, he could hand a task to a second copy of himself. A check that just passed on the same files is not run again at the end.
- **Finished work is not locked.** Once every check has passed, a command still runs: to read, to test, or to keep the app open for you. What it changes in the project is checked again.
- **A study is no longer held back from you.** He was sent back to ask again when you had answered already. It now goes to its card, with anything still open first, and you decide there.
- **What fits comes up when the work needs it.** A step on a file brings the skill made for such files (`paths` in its SKILL.md) and the rules of its folder. The app-design skill comes up on screens.
- **A skill he opened stays with him** when a task begins and after a summary. Before, one opened while planning was gone when the building began.
- A project without git keeps to its `.gitignore` too, so what an app saves while it runs is no change to the work.
- Main hears when a Coder took many steps that changed no file. The first count after a change was lost before, so it came twice as late.
- Main can hand back a finished task he finds wrong, and a mistake in a test file is repaired in its task, with no new plan.
- Main keeps his commands while a plan is written, so he can see what is installed before he plans on it.
- What a Coder leaves running, such as a test server, ends with his report, which names it. Main is told of a check or a command in the background that went quiet, and can end it.
- Web search works on Alibaba Cloud Model Studio too, for Main and for the advisors. Before, they were told their provider had none.
- `web_search` is offered only where the provider can search.
- The plan Mr. Code recommends says so on the choice itself.
- Alibaba models that sell it keep what they read between steps, at the provider's own price, and that price is counted.
- Only Main gives orders. The advisors suggest tests of the finished work, and he decides on each: he runs it, uses his own, asks its author, or leaves it out with a reason you see. Before, their tests ran by themselves, and one that could not be used came to you without him.
- A test of his own that broke is never quietly replaced by a softer one: you see both, and the report says why.
- A key he wrote in his own notes is taken out of MRCODE.md; your rules there stay as you wrote them.
- The phone keeps as many lines of thinking on screen as you chose in `/settings thinking_lines`.
- A plan whose check is a sentence, or a program this computer does not have, is told so while it is made, on every system and in a container.
- An advisor who does not answer about a study, a design or a plan holds nobody: Main can end the wait and go on with what the others said. The card names who did not read it.
- Windows has a sandbox: a command changes only the project, the folders you say yes to, a temp folder of its own and the package caches, and cannot read keys and logins. Where Windows does not let the network be closed, the approval says it is open. Where a folder cannot be held, such as on a FAT stick, nothing runs before you let it run outside. Git's own Unix programs (sh, grep, cat) cannot start in it: Mr. Code says so, and PowerShell's commands do the same.
- A commit is checked for the files it names: `git add new.txt` is no longer refused for an .env it does not take in. `git add .` still is, and so is `git add -f .env`, which went through before.
- A search in another folder never shows lines from the places that hold keys and logins, and those places are known on Windows too.
- Where the network cannot be closed (Linux without bubblewrap, some Windows), a language server runs the project's own code, so it starts only after the yes a command needs, or when you turned on errors after edits.
- A file set aside after a command never replaces one set aside before.
- Providers that call their chat models "language" show them in the list.
- In a code editor, a push or a deletion is always written in the chat for you to answer. The editor cannot approve it by itself.
- A command that ended well is no longer called failed because a program it started is still running.
- On Windows without Developer Mode, a check in a copy has the packages the project needs. Packages that are links themselves, as pnpm makes them, are there too.
- Closing the last window on the phone link closes its internet address too.
- When one advisor fails at the last reading, what the others said is kept: only the missing one is asked again.
- Words written with `/work` reach Main also when the plan is to be revised first.
- A test that broke stays the owner's to leave, also after its author wrote a new one. Only its author can take it back.
- A task's check counts, and needs no second yes, also when it runs together with other commands.
- A chat opened again with a "which plan" question asks only that. An answer you give while work runs joins that work, and what you were typing stays in the box.
- A request a provider refuses rests the model for two minutes at first, not thirty, when the request itself may be the reason.
- A backup model's price per request stays in the list.
- One that broke is not his to soften: he repairs the work, or brings it to you and you decide.
- A Coder that needs a file outside its task tells Main, and Main asks you for it when he hands the task over.
- When tests get weaker, Main looks first and is told to put them back. You are asked only for what he stands by.
- An advisor opens no card. What needs your yes, such as a folder outside the project, they name to Main.
- A resumed chat waits for you. After the short brief a card asks whether the open plan's work goes on; nothing starts before you say so, here or on the phone.
- You choose the plan in a run without a screen too: the run stops, the question waits in the window, and the talk goes on with your pick.
- Each step on the screen names the one who took it, and the header who is really at work, also while advisors read beside Main.
- The final proof runs a check that several tasks share once, not once for each. When one of them also measures, its run answers for the others.
- A trial stays in its copy, also at trusted, on every computer that has a sandbox. With none and nobody watching, it is not run.
- **Advisors speak to Main.** What an advisor says goes to Main, who weighs it and decides. Your chat shows one line for it; open it to read the whole.
- **A plan whose proof is what a program prints can be saved.** It was refused each time, however it was written.
- **Every provider's own facts.** What a model holds, its longest reply, its prices for long requests and whether it sees pictures are read from its provider's list each time Mr. Code opens, also for team members and backup models at other providers. Where a provider names no size, the model itself says when it is full, and that is remembered.
- **A model that cannot go on hands over at once.** No credit, a used-up free allowance, a spending limit, a refused key or a model that is not offered: the next backup model goes on, and one line says why. Where a provider says "no money" and "too fast" in the same words, it is asked again a few times first. A provider that is only busy is waited for, and asked again at least every five minutes; with backup models, a longer wait goes to the next one.
- **A summary is a summary.** When the model answers with a step of the work instead, it is asked again, and without one the conversation stays as it is.
- **Advisors remember.** An advisor goes on from what it read for the study when the design and the plan come, and opens only what is new. When files change it is told which; the finished work it always opens again.
- **Main decides on the form.** A missing label or a line in the wrong place no longer sends a study, a design or a plan back. Main hears it once, corrects that line or leaves it, and your yes is never refused for it. What you approved, your rules, private files, and a task with no files or no check are still held.
- **A small fix stays in its place.** Once the places are located, no task may change a file that is not among them. What must keep working is asked for again in the last run of the whole.
- **The work goes on by itself.** When a step or the final proof fails the same way again, Main is told to take another way before you are asked. When the design changed, he revises the plan without waiting for "continue", also in a run without a screen.
- **No circle at the end.** When a file changes while the last report is written, the final proof runs again by itself. Before, two steps could wait for each other, and the work stopped.
- A step held back because you wrote something new no longer counts as the same failure.
- **What people receive is always looked into.** A plan that wrote the folder with its full path skipped the search for private files. Now it is searched like any other.
- **A leak is mended, not agreed away.** When something private is found in what ships, only you can take a name off the plan's "Never ships" line.
- What could not be told about what people receive goes to Main at the end too, to try it or to say so in the report.
- A private list that names public files is no longer taken for a leak.
- **He says what he left out.** The closing report is asked for what was skipped, what nobody tried, and what was found and not repaired.
- A reading by the advisors that was cut off is no longer told as "nothing further". Main hears that nobody has spoken, and they read it again.
- Stopping a command in the background yourself starts no new turn.
- **Mr. Code's own messages to the models are short.** Finished tasks are one line, repaired faults are not told again, and a task's details are told once. Long lists of servers and plugins are counted, not named.
- An older copy of a study, design or plan no longer goes along from the turn after a newer whole one was sent.
- **The screen names the one who is really speaking and working.** An advisor or Coder at work in the background no longer takes Main's place in the header, on Main's words, or in "No response from".
- A long check output reaches Main as its start and end, with more of it in a file (`check_output_kb`).
- Removing a connected service, or giving it a new address, takes its sign-in off this computer, unless another service signs in at the same address. When the credential store refuses, you are told, and it stays listed.
- The tokens of your sign-ins never show in the chat, also when a service sends one back.
- A sign-in page opens only at a secure web address, and Mr. Code names the site.
- A service that is down for a moment no longer asks you to sign in again, and two windows share one renewal.
- When work is finished Mr. Code opens it in your browser, then suggests the way to live one step at a time: commit, push, deploy, and a look at the real address. Each step waits for your yes, as your permissions say.
- A folded line in the chat says who took the steps and what was read or searched, not only how many.
- A second Mr. Code window opened beside the first has a browser of its own.
- **He takes things whole.** He is told to ask in one step for every file and search he needs, and `run_command` takes several commands in one step: each has its own approval and undo, a failure stops none, and one report says which passed and which broke.
- **One run for the whole work.** At the end of a plan Main is asked for one run that goes through everything from start to end, the advisors' tests with it, and shows all that broke at once; before, every requirement needed a try of its own. The screens are seen in one walk too. A changed plan walks again only what changed and what that touches, and a fix stays a fix: anything else found is suggested, not added.
- The question which plan you want is kept when Mr. Code closes with it open.
- Two helpers working side by side no longer leave a finished task open with "was not kept".
- The design card shows the decisions under their own heading.
- A second window at work on the same project is said in plain words.
- **Faster, less reading twice.** A reader searches for Main and brings back only the places. Step after step for one thing each is pointed out, for every role.
- **An advisor is the same one every time.** What he read, said and objected to stays with him through the whole chat, to the last look, and after Mr. Code was closed.
- **An advisor gets the files with the question**, in one request, instead of opening them one after another. A file he has already comes again only when it changed. The finished work he still opens himself.
- **The next plan knows which checks were slow.** A finished job leaves them for this project, on your computer, until a later job shows them quick.
- **Slow checks are seen.** A check that takes a minute or more says so, and is left for the final proof instead of running beside every task.
- **Team members at another provider answer at their model's full length**, also over Anthropic's protocol, where 64,000 tokens was the limit.
- **Your own browser opens only on your yes.** Showing you the finished work in your browser is asked as that, and follows what you set for your browser under Restrictions.
- New work sent into an open plan adds to it: it cannot take the plan's place or remove a task that is built.
- What you said counts as your yes only as a whole sentence of yours, so a "do not" is never left out.
- `/unlock` takes the card of the change it filed with it, and the footer names the card that waits: a study is not called a plan.
- `mrcode run` ends with code 4 also when a card of the same chat still waits, or when he needs you and one does.
- A conversation is summarized when the model is nearly full, by its provider's own size and its provider's own count of tokens, the same for every provider. `context_tokens` in `/settings` sets less. A setting saved in one window counts in the others from their next message.
- A model's memory, longest reply, price and effort levels come from its provider's list, and the longest reply is no longer cut to a quarter of the memory. Where a provider names no longest reply but wants one, its own refusal gives it. In `/settings` you can set less.
- The effort levels Anthropic, DeepSeek and Mistral list for each model are read and offered. A provider that lists none is said to list none.
- Choosing a model, for Main or for the team, says what its provider gives it, and where you set your own limits.
- No limit of Mr. Code's own on how many tools a connected server brings.
- A key nobody has seen yet is known by its shape: a commit he types does not take it in, and Main is told which file a script wrote it into, also when the script made a commit of its own. A file that is moved keeps its place, whatever it holds.
- A limit is waited for when the provider says how long, whatever words it uses for the limit. No money left is still no wait.
- A command's time limit counts the command alone, not the looks for undo and keys around it.
- The skill check also finds a file that is downloaded first and run after, on Windows too.
- Once a study, a design or a plan is sent, nothing is changed in that turn before you answer its card.
- A task that is built cannot be turned into another one under its number.
- A yes is never read out of a sentence that says no, also when the "not" stands on the line before.

## 1.7.0

**New**
- He reads code as code, in about 200 languages: who calls what, what each file declares, and which files matter most. No language server is needed.
- He finds code by what it does, not only by its words. This runs on your computer and sends nothing out.
- He reads the documentation of a library in the version your project has.
- He learns which lines mended a failed check, uses that again when a check fails in nearly the same words, and drops it when it does not help. See it or remove it under `/memory`.
- Another phone can join with `/remote-control pair`, without unlinking the first.
- `/work` with a message gives the work your instructions, also before it starts.
- You see the model think, open and live, on the terminal and the phone. Click it to read all of it, or fold it with `/settings thinking_lines 0`.
- He works inside code editors that support the Agent Client Protocol, such as Zed and the JetBrains editors: `mrcode acp`.
- The study stands apart from the plan. It holds what you discussed, what was found and what the advisors said, and he gets its whole shape before he writes it. It ends with what he recommends; then he proposes which plan it needs and you choose: a full plan, a fix (what was found, where it is, only those lines), or open, going on together with no plan.

**Better**
- Cleaner screens, on the terminal and the phone: the plan, what changed, what you decide and real warnings. His own notes stay with him.
- Every list and card in the terminal has the same frame, arrow and spacing, and a color means the same everywhere: green is done, amber is careful, red is broken or left open.
- The message box is one box: ↑ and ↓ move through its lines, the wheel scrolls a long message, and what you selected is deleted at once. The arrows no longer replace or empty what you are typing.
- Shorter approval cards that say only what is asked, and always show the whole command.
- A model gets its own thinking back with every step, so it goes on from where it was instead of thinking it all again. This holds for every provider, in the form each one uses.
- The screen no longer holds the model up. Every word is taken when it arrives, and only what is new is drawn, also in a very long chat or a very long answer.
- Every step has a name: a command in the words of the model that runs it, or by its program. While it runs its newest lines are open, as the thinking is; when it ends a few stay, and a change shows in red and green what went out and came in. The whole command is one click away, and always on the approval card.
- Commands run at nearly their own speed: showing the output no longer holds them, and only files that changed are read again around each one. Undo stays.
- An edit no longer waits to hear who else uses the file: it comes with a later step.
- The first undo record of a large project is made much faster.
- Reads and searches asked for together run together. Edits and commands stay in order.
- What a model reads at once follows its own room, instead of one size for every model. A number you set in `/settings` still counts.
- Several files, or parts of files, are read in one step, as many as fit.
- A correction stays small: one wrong line of a plan, design or study is one line sent, and a repair changes only the lines at fault.
- A fault in the code found at the very end is repaired in its task, with no new plan. A corrected plan, design or study line is followed to the other lines it touches.
- When only the release was wrong, only the release is looked at again; every check runs once more at the end.
- A large project is read ahead as soon as he starts, and a file he knows is not opened again until it changes. The first reading is about twice as fast. What had no time is read on in the background, and he says what is missing.
- Steps that change nothing are noticed in a study too, not only in the building.
- Main leads the team: he answers the advisors, closes the talk after three rounds at most, and decides. This holds for the study, the design, the plan, the work and its last reading. Every round has the same form. After the first, the advisors get only the open point, his answer and what changed, and open the files themselves.
- After a repair Mr. Code runs his earlier tries to break the work again by himself: what the work does decides, not which lines changed.
- The goal, and what will show it, starts in the study's recommendation and leads the tasks and their checks, in a fix too.
- While the Coder builds, he holds the whole and tells it what is wrong, where, and the way.
- When several helpers work at once near your spending limit, they take turns, so it is passed by one call at most.
- An undo can take back one file of a step.

**Fixed**
- The advisors always have what you wrote, also what you write while the work runs. After a background result they could be told there was nothing.
- He no longer stops with "session is being saved in another terminal" when no other terminal is open.
- Two windows on one project keep both changes to the saved lists.
- A provider's error is shown in its own words, and a stopped reply is counted in the cost.
- What must never ship is read whole from the plan, also when the line wraps.
- `/fresh` works without a plan, and `/tasks` opens the task list.
- A failed server, plugin, skill or import says what failed.
- A card on the phone stays for as long as the terminal waits for your answer. Before, it went away after ten minutes, or when an answer did not fit.
- On the phone, words still waiting when you stop come back to the phone's own box, a plan that waits says so in the label, and the side chat no longer flashes while it answers.
- A git project with no commit yet is shown as one, with its branch.
- Uninstalling also ends the schedules, and an update cannot hang.

**Safer**
- Commands on your computer can no longer reach the phone link or read your list of connected servers.
- The phone's internet address closes when you turn the phone link off in the last window or unlink the phones.
- Git commands no longer print private files from the project's history.
- Keys are hidden on more paths: background output, server addresses, commits and one-word passwords.
- A command that sends something out is known by what it does, however it is written.
- Built with a newer Go and newer parts, and the build tools are fixed to exact versions.
- After a repair, the advisors read only what it changed. Their earlier tests run again as they are.
- An advisor's answer that cannot be read is asked for again. It no longer keeps a wrong test standing.
- A correction sent twice is made once.
- No plan is chosen before you close the study, in Trusted too. What the advisors said is in it, with what was done about each point. Only you skip it, with `/plan skip`.
- A study, design or plan sent to you stops him there: nothing more runs until you answer, alone or with a team, in Trusted too.
- A command tried in a copy stays in the copy, also when it names your project by its full path.
- A plan weighs what you mean, what was found and what can really be done. Its tasks and tests come from that. Only you give an exception to a clear rule of yours.
- A study says what the place is for: the project's own notes, comments, lists and settings, and what it is joined to.
- A study names the command that showed how it is today. Mr. Code keeps one record of what really ran, in a copy or not, and checks the name against it.

## 1.6.0

**New**
- Talk while he works. The main model stays free while the Coder, the advisors, commands and checks run.
- He talks with you first. A study sums up what you settled together, what he looked into and what he found.
- He says which way he takes, and your choice wins: answer, do it now, fix it, try it in a copy, or study, design and plan.
- Several Coders can build at once, each on its own files. A file in work is closed to the others.
- He sees the work running: he starts it, opens its address, and measures speed and results before a task counts as done.
- When a check keeps failing, he looks for the cause and opens again the step that was wrong.
- The data you approve for a plan is watched. If it changes, the work stops and you decide.
- What is handed out is built in a clean copy and tried the way people will get it.
- `/route` picks the company that serves your model on OpenRouter: fastest, cheapest, quickest or balanced.
- `/skills` lists his own skills, yours and the ones other agents keep, by subject, with one search.
- Your own words can go with any answer on a card, on the terminal and the phone.
- Your phone has a microphone button: speak, and your words are written in the box.

**Better**
- Much shorter instructions to the models, and old notes are no longer sent again.
- Each Coder gets the whole plan and only its own task.
- Checking while building is light: a task runs its own check, and only the finished tasks right before and after it are looked at again, never twice on the same files. The final proof still checks everything together.
- A server with many tools is searched when needed, not sent whole with every message.
- Messages say what is true: running and for how long, stopped and why, waiting for you.
- His tools take a request the way each model writes it: other names for a field, other kinds of search pattern, other languages.
- The main model, the Coder and the advisors each get their own short instructions.
- The advisors read in the background, so you can keep talking while they do.
- A summary of a long talk reads your messages in full, and older copies of a file are not sent again.
- A model that does not say how much it can hold gets a summary at 128,000 tokens. The `context_tokens` setting can be more, or 0 for none.
- Every card shows the team, and says it when nobody but the main model read it.
- An app, and a program that ends by itself, are seen running too, not only a service.
- A change to one file says who else uses it.
- A plan's card lets you correct what kind of project this is.
- A new chat knows what your last order without a plan did in the project.

**Fixed**
- `/loop` started in a new chat goes on, and says so when it ends.
- A search for Arabic letters, or with a pattern he could not read, no longer fails.
- Finding files by name in a folder no longer says there are none when they are there.
- A changed plan waits for your answer in every chat of the project, and one answer settles it.
- The `start`, `stop` and `summary` hooks run without the window too.

**Safer**
- Moving a conversation to another project asks you first.
- A private file or a key is looked for in what is handed out, not only in the code.
- A test that was made weaker is put back, and the advisors write their own tests of the finished work.
- A plan that reads data you did not approve is pointed out before the work starts.
- What one plan taught him is used later only when that whole plan was proven.

**To know**
- He can keep a rule for all your projects from a normal talk. It asks first, except at Trusted.
- An advisor's test of the finished work can change a file of your project. He names the file and stops until it is back, and `/undo` brings it back too.
- If a changed plan waits for your yes, answer it before you update.
- `/todo` shows the open plan's tasks. The separate list he kept without a plan is gone.
- Every request tells your provider it comes from Mr. Code. Nothing about you or your project is added.
