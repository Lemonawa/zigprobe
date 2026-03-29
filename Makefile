.PHONY: all web host agent clean

all: web host agent

web:
	@echo "Building web console..."
	cd web && npm install && npm run build

host: web
	@echo "Building Go host..."
	mkdir -p build
	rm -rf host/cmd/zigprobe-host/dist
	cp -r web/dist host/cmd/zigprobe-host/dist
	cd host && go build -o ../build/zigprobe-host ./cmd/zigprobe-host

agent:
	@echo "Building Zig agent..."
	mkdir -p build
	cd agent && zig build -Doptimize=ReleaseSafe
	cp agent/zig-out/bin/zigprobe-agent build/

clean:
	rm -rf build
	rm -rf host/cmd/zigprobe-host/dist
	rm -rf web/dist
	cd agent && rm -rf zig-cache zig-out
