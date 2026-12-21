#!/bin/sh
set -eu
cd /home/rus/milla-enrich
exec 9>/var/lock/milla-vault.lock
flock 9
set -a
. ./env
set +a
mkdir -p weechat
rsync -a --timeout=60 \
	'rus@aria:.weechat/logs/irc.wdma.#chill.weechatlog' \
	'rus@aria:.weechat/logs/irc.wdma.#naschat.weechatlog' \
	'rus@aria:.weechat/logs/irc.wdma.#wdma.weechatlog' \
	weechat/
./milla catchup-weechat -vault vault \
	-log 'weechat/irc.wdma.#chill.weechatlog' \
	-log 'weechat/irc.wdma.#naschat.weechatlog' \
	-log 'weechat/irc.wdma.#wdma.weechatlog'
./milla enrich-vault -vault vault -since 2026-11-25
