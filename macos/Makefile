# AMM — native menu bar mouse mover for macOS (Apple Silicon + Intel)
#   make          build a universal build/AMM.app
#   make run      build and open it
#   make install  copy to /Applications and open it
#   make clean

APP      := build/AMM.app
SRC      := Sources/main.swift
MIN_OS   := 12.0
SWIFTC   := xcrun swiftc
FLAGS    := -O -swift-version 5 -framework Cocoa -framework IOKit -framework ApplicationServices

.PHONY: all build run install clean

all: build

build: clean
	mkdir -p $(APP)/Contents/MacOS $(APP)/Contents/Resources
	$(SWIFTC) $(FLAGS) -target arm64-apple-macos$(MIN_OS)  $(SRC) -o build/AMM-arm64
	$(SWIFTC) $(FLAGS) -target x86_64-apple-macos$(MIN_OS) $(SRC) -o build/AMM-x86_64
	lipo -create build/AMM-arm64 build/AMM-x86_64 -output $(APP)/Contents/MacOS/AMM
	rm -f build/AMM-arm64 build/AMM-x86_64
	cp Resources/Info.plist  $(APP)/Contents/Info.plist
	cp Resources/AppIcon.icns $(APP)/Contents/Resources/AppIcon.icns
	codesign --force --sign - $(APP)
	@lipo -archs $(APP)/Contents/MacOS/AMM

run: build
	open $(APP)

install: build
	@# APFS is case-insensitive: /Applications/AMM.app == the old amm.app.
	@if [ -d /Applications/AMM.app ] && \
	   [ "$$(defaults read /Applications/AMM.app/Contents/Info CFBundleIdentifier 2>/dev/null)" != "com.qi.amm" ]; then \
	   echo "An older amm.app (not this build) is in /Applications. Quit it and move it to the Trash, then run make install again."; \
	   exit 1; fi
	-pkill -x AMM
	rm -rf /Applications/AMM.app
	ditto $(APP) /Applications/AMM.app
	open /Applications/AMM.app

clean:
	rm -rf build
