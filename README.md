# delivery: the CLI of Delivery

Delivery is a programming game: you run a delivery company in a city, by code. This is the tool
for your terminal. With it you look at your city and send commands from outside, whatever language
your program is in, and you run a whole city on your own machine to try your code.

```
$ delivery login
Access key:
Signed in as ana-k.
$ delivery use riverton
Now working in the city "Riverton".
$ delivery car 2 go-to 14 --reason "trying a route by hand"
accepted
$ delivery status
$ delivery code status
```

You make an access key on the game's website, in **Settings**. `delivery help` lists every call, and
`delivery help <call>` says more about one.

## Installing and updating

On Linux and on a Mac, type:

```
curl -fsSL https://delivery.simgit.io/cli/install.sh | sh
```

On Windows, type in PowerShell:

```
irm https://delivery.simgit.io/cli/install.ps1 | iex
```

**The same line brings an old CLI up to date.** `delivery version` says which one you have.

- The script comes from the game's server, and so does the program: it is always the one that fits the game.
  You find both scripts in this repository, `install.sh` and `install.ps1`.
- It puts one file into `~/.local/bin`, or into `%LOCALAPPDATA%\Programs\delivery` on Windows, and changes
  nothing else. When your terminal does not look for programs there, it says which line to type.
  `DELIVERY_BIN` in the environment names another folder. Another program with the name `delivery` is never
  replaced: the script stops and says so.
- It checks the SHA-256 of what it downloads. When something goes wrong, the CLI you had stays.
- To remove the CLI, delete that file. `delivery logout` before it forgets your access key.

With Go you can also build it yourself: `go install github.com/oduvan/simgit-delivery-cli@latest`. The program
then has the name `simgit-delivery-cli`.

`delivery code check` asks the game whether the code in this folder would be accepted, before you push it.
`delivery code status` says which version of your program runs, what became of your last push, and which
errors there were. `--errors` shows them in full.

## A city on your machine

```
$ delivery run main.py --new --ticks 2000
Downloading the runner, 9.6 MB: rules version 1.
Local run · a new city · seed 4711 · rules version 1
Look at it: http://127.0.0.1:53211/cities/1
```

- The rules of the game run on your machine, with no cost and no risk for your live company. For a
  program in Python you need Python 3.10 or newer, and for one in Go (`delivery run main.go --new`) Go
  1.24 or newer. The runner brings the library of the game with it, for both.
- `--with other.py` lets a second program play, with a company of its own. One may be in Python and the
  other in Go. `--speed full` goes as fast as it can. `--debug` waits until you start the program in
  your editor or your debugger. `delivery help run` lists every option.
- `--from my-test-town` in place of `--new` starts in your own solo city as it is now, with its orders, its cars and your
  memory, and `--at 3380` as it was at a past tick. A shared city starts 1000 ticks ago, or where `--at` says, and only
  your company is run: everything else happens as it did there. The real city does not notice.
- The first run downloads the runner from the server and checks it. After that, a run downloads one
  only when the game has a newer one. `--offline` does not ask the server at all.
  `delivery runner list` shows the runners on your machine, and `delivery runner clean` removes all
  but the newest.
- Your programs get the environment of your terminal, but never your access key.
- A program in Go is built before the run begins: all the code in the folder of the file, with the
  `go.mod` of its module, which is not changed. When it does not build, there is no run, and you read
  what Go says.
- When the run ends, it ends your programs. What a program of yours started itself is yours to end.

## For your own programs

- `--json` prints the answer as data, one line of JSON. An error is `{"error": "…"}`,
  with a `"code"` next to it when the game has one for it.
  `delivery help --json` lists every call as data.
- A call ends with a number: **0** it worked, **1** the CLI broke, **2** the line cannot be read, or
  names something that is not there, **3** the game refused it, **4** you are not allowed to do it,
  **5** the server could not be reached or could not answer. A local run also has **6**, a program
  ended by itself or does not build, and **7**, the run could not have its starting point. **8** says that
  this CLI and the game do not fit together, because one of them is too old: see below. **130** means
  that you pressed Ctrl-C. "I could not find out" never looks like "it worked".
- When the answer to a command got lost, the CLI asks again, and the game does the command once. When
  no answer comes at all, it ends with 5 and says that the command may have been done. Look before
  you send it again.
- `DELIVERY_KEY`, `DELIVERY_CITY` and `DELIVERY_SERVER` in the environment take the place of
  `delivery login`, `delivery use` and `--server`, and go before what you chose with them.

## When the CLI and the game do not fit

The game changes, and your CLI does not change by itself. It tells the game which version of the player
API it was made for, and the game says when the two no longer fit. The command is then not done, and the
CLI ends with 8 and says what to do:

- **The CLI is too old**: type the line that installed it once more. See "Installing and updating".
- **The CLI is too new**: the game is older than it. This happens for some minutes while the game gets its
  new version, or with a server of your own that you did not update.

The same goes for a runner and the CLI. A local run takes the newest runner by itself, so there it only
happens with an old CLI, or with `--offline`. `delivery version` says which version of the API your CLI was
made for.

## Your access key

The key is kept in the folder your system has for the settings of programs, in
`delivery/settings.json`. Only your own user can read the file. The CLI sends a key to the server it
was made for and to nobody else, and never over a line that is not encrypted, except to your own
machine.

## How it is made

- `internal/calls/calls.go` and `internal/deliveryapi/api.go` hold every command, every operation, every
  piece of readable data and every shape of the player API. They are **generated** from the game's
  API description and written here by the game's release step. Never edit them by hand.
- `internal/localrun` builds the programs in Go, starts the runner and the programs of a local run, and
  ends all of them.
  `internal/runner` downloads runners and keeps them. The rules of the game are in the runner, and
  nothing here knows one.
- Everything else is written by hand and knows no command by name, so a new command in the game
  needs no change here.

## Building and testing it

It needs Go in the version `go.mod` names.

```sh
go build -o delivery .
go test ./...
```

The tests need no server, no network and no Python: the test binary plays the runner and the programs
in Python of a local run. The game tests this CLI against its real server and its real runner too.
