#!/bin/sh
# Installs delivery, the CLI of the game Delivery. Typed again, the same line brings it up to date:
#
#   curl -fsSL https://delivery.simgit.io/cli/install.sh | sh
#
# It puts one file, the program, into ~/.local/bin, and changes nothing else on your machine. In
# DELIVERY_BIN you can name another folder, and in DELIVERY_SERVER another server of the game. It never
# asks for more rights than you have. On Windows it is install.ps1.
set -eu

# The last line starts it. So when only a part of this script arrives, nothing happens.

stop() {
	printf 'delivery was not installed: %s\n' "$1" >&2
	exit 1
}

has() { command -v "$1" >/dev/null 2>&1; }

# get downloads an address into a file.
get() {
	if has curl; then
		curl -fsSL -o "$2" "$1"
	else
		wget -q -O "$2" "$1"
	fi
}

# sha prints the SHA-256 of a file, and never sees its name: for a name with a \ in it the sum would get a sign more.
sha() {
	if has sha256sum; then
		sha256sum
	elif has shasum; then
		shasum -a 256
	else
		openssl dgst -sha256 -r
	fi <"$1"
}

# quoted prints a text as it stands between two ' of a shell.
quoted() { printf '%s' "$1" | sed "s/'/'\\\\''/g"; }

main() {
	server=${DELIVERY_SERVER:-https://delivery.simgit.io}
	case $server in
	*://*) ;;
	*) server=https://$server ;; # without it, curl takes the open line
	esac
	server=${server%/}
	folder=${DELIVERY_BIN:-${HOME:?}/.local/bin}
	case $folder in
	/*) ;;
	*) folder=$PWD/$folder ;;
	esac
	has curl || has wget || stop "it needs curl or wget for the download. Install one of them, and try again"
	has sha256sum || has shasum || has openssl || stop "it needs sha256sum, shasum or openssl to check the download. Install one of them, and try again"

	case $(uname -s) in
	Linux) os=linux ;;
	Darwin) os=darwin ;;
	MINGW* | MSYS* | CYGWIN*) stop "on Windows, type this line in PowerShell: irm $server/cli/install.ps1 | iex" ;;
	*) stop "there is no delivery for $(uname -s)" ;;
	esac
	case $(uname -m) in
	x86_64 | amd64) arch=amd64 ;;
	arm64 | aarch64) arch=arm64 ;;
	*) stop "there is no delivery for a processor of the kind $(uname -m)" ;;
	esac
	# On a new Mac, a terminal that was made for the older ones says that it is one of those.
	if [ "$os" = darwin ] && [ "$(sysctl -n hw.optional.arm64 2>/dev/null)" = 1 ]; then
		arch=arm64
	fi
	file=delivery-$os-$arch

	mkdir -p "$folder" || stop "the folder $folder cannot be made"
	folder=$(cd "$folder" && pwd)
	[ ! -d "$folder/delivery" ] || stop "$folder/delivery is a folder, so the program cannot have this name"
	# Every program of ours holds the name of its repository.
	[ ! -e "$folder/delivery" ] || grep -q simgit-delivery-cli "$folder/delivery" ||
		stop "$folder/delivery is another program, and it stays. Name another folder in DELIVERY_BIN"
	# What comes is made and checked next to its place. Only the last step gives it its name, so an older
	# program is there and works until then.
	new=$(mktemp -d "$folder/.delivery.XXXXXX") || stop "nothing can be written into $folder"
	trap 'rm -rf "$new"' EXIT
	trap 'exit 130' INT
	trap 'exit 143' TERM HUP

	echo "Downloading delivery for $os/$arch from $server"
	get "$server/cli/sha256sums" "$new/sums" || stop "the download from $server did not work"
	want=
	while read -r sum name; do
		[ "$name" != "$file" ] || want=$sum
	done <"$new/sums"
	[ -n "$want" ] || stop "$server has no delivery for $os/$arch"
	get "$server/cli/$file" "$new/delivery" || stop "the download from $server did not work"
	got=$(sha "$new/delivery") || stop "the download cannot be checked"
	[ "${got%% *}" = "$want" ] || stop "what arrived is not what the server has. Try again"
	chmod 755 "$new/delivery"
	"$new/delivery" version >/dev/null || stop "the program does not start on this machine"
	mv -f "$new/delivery" "$folder/delivery" || stop "it could not be put into $folder"
	echo "Installed as $folder/delivery"

	case ":$PATH:" in
	*":$folder:"*)
		first=$(command -v delivery)
		[ "$first" = "$folder/delivery" ] || echo "Your terminal finds another program with this name first: $first"
		;;
	*)
		shell=${SHELL:-} # a plain container does not say it
		shell=${shell##*/}
		file=.profile
		case $os-$shell in
		*-zsh) file=.zshrc ;;
		linux-bash) file=.bashrc ;;
		darwin-bash)
			# On a Mac, bash reads only the first of these that is there. A new one would switch the others off.
			for file in .bash_profile .bash_login .profile .bash_profile; do
				[ ! -e "$HOME/$file" ] || break
			done
			;;
		esac
		if [ "$shell" = fish ]; then
			line="fish_add_path '$(printf '%s' "$folder" | sed "s/[\\\\']/\\\\&/g")'"
		else
			new_path="export PATH=\"$(printf '%s' "$folder" | sed 's/[\\"$`]/\\&/g'):\$PATH\""
			line="echo '$(quoted "$new_path")' >> ~/$file"
		fi
		echo "Your terminal does not look for programs in this folder yet. Type this line, and then open a new terminal:"
		printf '  %s\n' "$line"
		;;
	esac
	login="delivery login"
	[ "$server" = https://delivery.simgit.io ] || login="$login --server $server"
	echo "Next, make an access key in Settings on $server, and type: $login"
}

main
