SDK      := ../vendor/iPhoneOS9.3.sdk
TARGET   := armv7-apple-ios8.0
NAME     := WireGuardPairing
BUNDLE   := build/$(NAME).frappliance
CFLAGS   := -target $(TARGET) -isysroot $(SDK) -fobjc-arc -Os -g -Wall \
            -Wno-unused-function -Wno-deprecated-declarations -Ivendor
LDFLAGS  := -target $(TARGET) -isysroot $(SDK) -bundle -undefined dynamic_lookup \
            -framework Foundation -framework UIKit -framework QuartzCore \
            -framework CoreGraphics -Wl,-w

all: $(BUNDLE)

$(SDK):
	@echo "SDK missing: expected the existing iPhoneOS 9.3 SDK at $(SDK)" >&2; exit 1

build/Pairing.o: src/Pairing.m vendor/BackRow.h | $(SDK)
	@mkdir -p build
	clang $(CFLAGS) -c $< -o $@

$(BUNDLE): build/Pairing.o Info.plist $(wildcard Resources/* Resources/*/*)
	rm -rf $(BUNDLE)
	mkdir -p $(BUNDLE)
	clang $(LDFLAGS) -o $(BUNDLE)/$(NAME) build/Pairing.o
	cp Info.plist $(BUNDLE)/Info.plist
	cp -R Resources/* $(BUNDLE)/
	ldid -S $(BUNDLE)/$(NAME)
	@echo "built and signed $(BUNDLE)"

install: $(BUNDLE)
	@test -n "$(HOST)" || (echo "usage: make install HOST=root@<apple-tv-host>"; exit 1)
	./install.sh "$(HOST)"

clean:
	rm -rf build

.PHONY: all install clean
