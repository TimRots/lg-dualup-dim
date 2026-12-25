# lgdim: CLI + GNOME Shell panel menu for dimming the LG 28MQ780 below its OSD minimum.
#
#   make install        build and install the CLI and the GNOME extension for this user
#   make test           Go unit tests
#   make render         render the menu in a sandboxed headless GNOME Shell (fake lgdim)
#   make dist           release files in dist/ (needs a clean, tagged checkout)
#   make stylesheets    regenerate stylesheet*.css from gnome-extension/tools/gen-stylesheets.py
#   sudo make udev      let the logged-in user open the monitor's HID bridge (needed on most systems)

PREFIX  ?= $(HOME)/.local
BINDIR  ?= $(PREFIX)/bin
UUID    := lgdim@lgdim.local
EXTSRC  := gnome-extension/$(UUID)
EXTDIR  ?= $(HOME)/.local/share/gnome-shell/extensions/$(UUID)
EXTFILES := metadata.json extension.js stylesheet.css stylesheet-dark.css stylesheet-light.css

.PHONY: all build test install install-cli install-extension uninstall stylesheets render dist udev

all: build

build:
	go build -o bin/lgdim ./cmd/lgdim

test:
	go test ./...

install: install-cli install-extension

install-cli: build
	install -Dm755 bin/lgdim $(BINDIR)/lgdim

install-extension:
	install -d $(EXTDIR)
	cd $(EXTSRC) && install -m644 $(EXTFILES) $(EXTDIR)/
	@if gnome-extensions enable $(UUID) 2>/dev/null; then \
	  echo "Enabled $(UUID)."; \
	else \
	  python3 -I gnome-extension/tools/enable-at-login.py $(UUID) && \
	  echo "Installed $(UUID). GNOME Shell loads it at your next login (log out and back in)."; \
	fi

uninstall:
	-gnome-extensions disable $(UUID) 2>/dev/null
	-python3 -I gnome-extension/tools/enable-at-login.py --remove $(UUID)
	rm -rf $(EXTDIR)
	rm -f $(BINDIR)/lgdim

stylesheets:
	python3 -I gnome-extension/tools/gen-stylesheets.py

render:
	test/shell-harness/run.sh /tmp/lgdim-harness/out

dist:
	scripts/dist.sh

udev:
	install -Dm644 contrib/70-lgdim.rules /etc/udev/rules.d/70-lgdim.rules
	udevadm control --reload
	udevadm trigger --subsystem-match=hidraw
