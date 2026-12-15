CC ?= gcc
COBC ?= cobc
PKG_LIBS := $(shell pkg-config --cflags --libs gtk+-3.0 sqlite3 libcrypto)
PKG_CFLAGS := $(shell pkg-config --cflags gtk+-3.0 sqlite3 libcrypto)
CFLAGS := -O3 -Wall -Wextra -Wno-unused-parameter -pthread $(PKG_CFLAGS)
LDFLAGS := -pthread $(shell pkg-config --libs gtk+-3.0 sqlite3 libcrypto) -lm

C_OBJS := build/sqlite_crypto_shim.o build/gtk_ui.o build/local_proxy.o build/chrome_cdp.o build/cobol_runtime_bridge.o

COB_SRCS := src/FLOWPILOT-MAIN.cob src/QUEUE-ENGINE.cob src/PROXY-ENGINE.cob src/BENCH-ENGINE.cob
TARGET := bin/flowpilot-cobol

.PHONY: all clean test

all: $(TARGET)

build:
	mkdir -p build

bin:
	mkdir -p bin

build/sqlite_crypto_shim.o: c_shim/sqlite_crypto_shim.c c_shim/sqlite_crypto_shim.h | build
	$(CC) $(CFLAGS) -Ic_shim -c $< -o $@

build/gtk_ui.o: c_shim/gtk_ui.c c_shim/gtk_ui.h | build
	$(CC) $(CFLAGS) -Ic_shim -c $< -o $@

build/local_proxy.o: c_shim/local_proxy.c c_shim/local_proxy.h | build
	$(CC) $(CFLAGS) -Ic_shim -c $< -o $@

build/chrome_cdp.o: c_shim/chrome_cdp.c c_shim/chrome_cdp.h | build
	$(CC) $(CFLAGS) -Ic_shim -c $< -o $@

build/cobol_runtime_bridge.o: c_shim/cobol_runtime_bridge.c c_shim/cobol_runtime_bridge.h c_shim/sqlite_crypto_shim.h c_shim/gtk_ui.h c_shim/local_proxy.h c_shim/chrome_cdp.h | build
	$(CC) $(CFLAGS) -Ic_shim -c $< -o $@

$(TARGET): $(COB_SRCS) $(C_OBJS) | bin
	$(COBC) -x -O2 -free -I src -Wall $(COB_SRCS) $(C_OBJS) -Q "-pthread $(LDFLAGS)" -o $@
	strip --strip-unneeded $@

test: $(TARGET)
	./$(TARGET) --data-dir /tmp/fp_cobol_unit_test test
	rm -rf /tmp/fp_cobol_unit_test

clean:
	rm -rf build bin
