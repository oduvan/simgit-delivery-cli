# delivery: the CLI of Delivery

Delivery is a programming game: you run a delivery company in a city, by code. This is the tool
for your terminal. With it you look at your city and send commands from outside, whatever language
your program is in.

```
$ delivery login
Access key:
Signed in as ana-k.
$ delivery use riverton
Now working in the city "Riverton".
$ delivery car 2 go-to 14 --reason "trying a route by hand"
accepted
$ delivery status
```

You make an access key on the game's website, in **Settings**. `delivery help` lists every call, and
`delivery help <call>` says more about one.

## For your own programs

- `--json` prints the answer as data, one line of JSON. An error is `{"error": "…"}`.
- A call ends with a number: **0** it worked, **1** the CLI broke, **2** the line cannot be read, or
  names something that is not there, **3** the game refused it, **4** you are not allowed to do it,
  **5** the server could not be reached or could not answer. "I could not find out" never looks like
  "it worked".
- `DELIVERY_KEY`, `DELIVERY_CITY` and `DELIVERY_SERVER` in the environment take the place of
  `delivery login`, `delivery use` and `--server`.

## Your access key

The key is kept in the folder your system has for the settings of programs, in
`delivery/settings.json`. Only your own user can read the file. The CLI sends a key to the server it
was made for and to nobody else, and never over a line that is not encrypted, except to your own
machine.

## How it is made

- `internal/calls/calls.go` and `internal/deliveryapi/api.go` hold every command, every operation, every
  piece of readable data and every shape of the player API. They are **generated** from the game's
  API description and written here by the game's release step. Never edit them by hand.
- Everything else is written by hand and knows no command by name, so a new command in the game
  needs no change here.

## Building and testing it

It needs Go in the version `go.mod` names.

```sh
go build -o delivery .
go test ./...
```

The tests need no server and no network. The game tests this CLI against its real server too.
