package controlcmd

// Usage is the server commands' usage text.
const Usage = "Plans and tasks accept names or IDs, ignoring case. --repo also accepts a short name.\n" +
	"engine plan session open <idea> | close [<plan>]   (any work session in the repository. Open a linked draft or omit the plan to close your own conversation.)\n" +
	"engine serve\n" +
	"engine serve --foreground [--db <path>] [--token-file <path>] [--listen 127.0.0.1:7331] [--advertise <origin>]\n" +
	"engine serve --backup <path> [--db <path>] [--token-file <path>]\n" +
	"engine serve --upgrade-hold <run> --commit <sha> --hosts <host>,… [--db <path>] [--token-file <path>]   (engine upgrade's own step)\n" +
	"engine do --repo <repo> --word <word> --title <text> --body-file <path|-> [--tier <tier>] [--requires <caps>] [--priority P0|P1|P2] [--after <ids>] [--harness <name> --pin-reason <reason> [--api-key-name <name>]]\n" +
	"engine repo short <repo> <name> --version <n>   (operator only, as is every change of a repository)\n" +
	"engine repo behind <repo> strict|relaxed [--rule-file <toml>] --version <n>\n" +
	"engine repo follow-ups <repo> on|off --version <n>\n" +
	"engine follow-up <task> --version <n> --title <title> --body-file <path|-> --fingerprint <key> [--blocking]\n" +
	"engine repo add --title <name> --slug <owner/name> --remote <git-url> [--requires <cap>,…] [--instructions <text> | --instructions-file <path|->]\n" +
	"engine repo edit <id> --version <n> [--requires <cap>,…] [--instructions <text> | --instructions-file <path|->]\n" +
	"  With neither setting, repo edit clears all required capabilities.\n" +
	"engine repo show <id>\n" +
	"engine plan|task edit <id> [--version <n>] --priority P0|P1|P2 (tasks also accept inherit)\n" +
	"engine plan create --repo <repo> --word <word> --title <text> --body-file <path|-> [--priority P0|P1|P2] [--delivery task|plan] [--harness <name> --pin-reason <reason>]\n" +
	"engine plan|task edit <id> [--version <n>] [--title <text>] [--body-file <path|->] [--plan <plan>|--alone (task only)] [--depends <ids>] [--requires <caps>] [--tier <tier>] [--harness <name> --pin-reason <reason>] [--api-key-name <name>]\n" +
	"  An edit changes only the fields it names; an empty value, as in --harness=, clears one.\n" +
	"engine initiative …   (alias init; engine initiative --help for its usage)\n" +
	"engine session …   (gives research or planning to a session of its own, on a server that serves it; engine session --help for its usage)\n" +
	"engine plan create|edit … [--initiative <initiative>] [--idea[=false]] [--order <n>] [--result <text>] [--lesson <text>]   (the plan's place in an initiative; an empty --initiative= leaves it, and a session does not change that of its own plan)\n" +
	"engine plan finish <idea> --pr <url> --result <text> --lesson <text>   (operator only: an idea done outside engine)\n" +
	"engine plan preview <id>   (what switching its delivery takes: its blockers, and the version and snapshot to switch with)\n" +
	"engine plan delivery <id> --version <n> --delivery task|plan [--snapshot <hash>]   (any session of the repository, after preview)\n" +
	"engine repo delivery <id> --version <n> --delivery task|plan   (operator only, sets the default)\n" +
	"engine repo gates <id> --version <n> --focused <command> --full <command> [--check <name>]... [--full-refresh]   (replaces the gate contract)\n" +
	"engine task create --repo <repo> --word <word> --plan <id> --title <text> --body-file <path|-> [--priority P0|P1|P2] [--harness <name> --pin-reason <reason> [--api-key-name <name>]]\n" +
	"  Any session creates and edits plans and tasks of its repository. A pin, a key and, once approved, an override are the operator's. A running task adding to its own plan also takes [--waiters <ids>|none].\n" +
	"  --waiters names the plan's tasks that wait for the added one: by default each that waits for the task adding it.\n" +
	"engine plan approve <plan> --quote <the operator's words>   (any work session in the repository. Starts the plan with verified words typed here after the last plan or card edit.)\n" +
	"engine plan show|list|edit|approve|state <id> [--version <n>] [--state <state>]\n" +
	"engine drop|reopen|delete|restore <plan-or-task-id>... [--why <text>] [--version <n>]   (all or none; a version goes with one; delete and restore take an initiative too)\n" +
	"  Dropping a plan ends its work and planning conversation. Reopening restores the work. Delete hides the item after dropping it. Restore undoes deletion.\n" +
	"  A session drops and reopens too, saying why it drops approved work, but not its own task or plan, nor reopens what the operator dropped.\n" +
	"  engine plan cancel <plan-id> and engine task cancel <task-id> drop one.\n" +
	"engine plan stop <plan-id> [--why <text>]   (a session must say why; its own task's plan stops with that task)\n" +
	"engine task show|list|edit|state <id> [--version <n>] [--state <state>]   (any session retries a failed task with --state todo, unless the operator failed it)\n" +
	"engine lint <plan-id>\n" +
	"engine task complete-external <task-id> --version <n> --pr <url>\n" +
	"engine plan|task override <id> --state <state> --why <text> [--pr <url>] [--force] [--version <n>]   (operator only: sets the status whatever it is, ending what the old one held; --pr goes with done; --force ends a launch of unknown outcome, or a plan move that never settles)\n" +
	"engine task merge-extend <task-id> --body <reason>\n" +
	"engine task merge-ready <task-id> --pr <url> --head <sha> --method squash|merge|rebase --verdict APPROVED [--result <line>]   (a plan's final request adds integrate's evidence flags but --form, --base the expected base)\n" +
	"engine task merge-approve <task-id> --head <sha> --body <why>   (operator only: the queue may merge the task's PR at that head while it is behind its base)\n" +
	"engine task integrate <task-id> --base <sha> --head <sha> --tree <sha> --scope docs|focused|full [--form task|sync] [--refresh-base <sha>] --ran '<passed|failed> <command>'... --started <time> --ended <time> --verdict APPROVED --evidence <text> [--result <line>]\n" +
	"  --result, as on merge-ready, is one line of at most 120 characters on what the task delivers, kept with it once done.\n" +
	"engine task checkpoint <task-id>\n" +
	"engine task final-wait <task-id> --pr <url> --head <sha>\n" +
	"engine task final-turn <task-id>\n" +
	"engine task final-extend|final-release <task-id> --body <text>   (final-release also takes integrate's evidence flags but --form)\n" +
	"engine task cleaned <task-id> [--left <text>]\n" +
	"engine task finish <task-id> --result <line>   (its own session: done with nothing to land, which its host confirms: no commit, no uncommitted change, no pull request)\n" +
	"engine task stop <task-id> [--why <text>]   (any session of the repository may, and must say why)\n" +
	"engine task resume <task-id>   (any repository session may lift a recovery hold. Operator stops stay protected)\n" +
	"engine task wait <task-id> --after <task-id> --version <n>   (ends the task's session until the other task is delivered: commit and push your own first)\n" +
	"engine task move <task-id> [--host <host>] [--harness <harness>] [--why <text>] [--yes]   (a session moves its own task with --host and --why, another with --why; --yes, and another's --harness, are the operator's)\n" +
	"engine unattended <id> [on|off|inherit [--wait <duration>] [--decider recommendation|agent]]\n" +
	"engine decisions [--repo <repo>] [--since <RFC3339>]\n" +
	"engine decide <question> <answer> --why <text> --undo <text>\n" +
	"engine overturn <decision> <answer>\n" +
	"engine summary [--json]\n" +
	"engine ps\nengine run <plan-id> [--after <plan-or-task-id>,…]   (waits until they are done; a session runs no plan the operator stopped, and keeps the operator's waits)\nengine updates <id> [--after <sequence>]\n" +
	"engine tell <id> <text> [--operator]   (to the operator: at most 4000 characters)\n" +
	"engine step <id> <text>   (what the session is doing now: one line of at most 80 characters, which wakes no one)\n" +
	"engine ask <id> <lead> [--why <text>|--why-file <path|->] [--choice <text>]... [--recommend <index from 0>] [--class <hard-stop class>] [--undo <text>] [--reserved hands|red-merge] [--merge-head <sha>]\n" +
	"  --merge-head adds the choice Merge tested head: picking it approves merging the task's PR at that head while behind.\n" +
	"engine inbox [--operator]\n" +
	"engine reply|resolve <sequence> [<text>]\n" +
	"engine answered <question> <decision> --quote <words>   (a session's own question: the operator's words, as typed in its pane)\n" +
	"engine queue [--host <host>] [--json] [--watch]   (what holds the fleet's slots and what waits for them)\n" +
	"engine merge-queue <repo-or-plan-id>\n" +
	balanceUsage + "\n" +
	"engine host status --all [--json]\n" +
	"engine host log <host> [--before <sequence>]   (what the coordinator noted about the host, newest first)\n" +
	"engine host pause|resume <host> [--json]\n" +
	quietUsage + "   (any work session can hold a host for up to 3 hours and release its own hold. Alone, shows the hold and what still runs.)\n" +
	"engine host move <host> [--harness <harness>] [--yes] [--json]\n" +
	"engine recovery status [--json]\n" +
	"engine review submit|dispose|list|metrics …   (engine review for its usage)\n" +
	"engine timeline <task-id> [--json]\n" +
	"engine report status [--json]\n" +
	"engine report progress [--since <when>] [--until <when>] [--json]\n" +
	"engine report settings [<setting> <value>] [--json]\n" +
	"engine export reviews|timeline [--repo|--plan|--task|--model <id>] [--since|--until <when>]   (JSON Lines)\n" +
	"engine archive list <task-id|run-id> [--json]\n" +
	"engine archive get <run-id> <file> [--out <path>]\n" +
	"engine attempt list [<task-id>]\n" +
	"engine attempt reconcile <attempt-id> <evidence> | --body <evidence>\n" +
	"All writes accept --request-key <key>; a repository's changes, a session's and an edit that replaces a body require --version. Output is JSON unless a command says otherwise.\n"
