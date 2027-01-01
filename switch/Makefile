# Fetch on the host so that the Switch build can run without network access.
BOREALIS_REV := 8eb473b0fe179c4987152b6748ab4365968d9b10
BOREALIS := build/borealis
JOBS ?= 4

.PHONY: all borealis nro preview clean

all: borealis
	$(MAKE) nro

nro:
	cmake -G Ninja -S . -B build/nx -DPLATFORM_SWITCH=ON -DCMAKE_BUILD_TYPE=Release
	cmake --build build/nx --target nro -j $(JOBS)

borealis:
	@if [ "$$(git -C $(BOREALIS) rev-parse HEAD 2>/dev/null)" != "$(BOREALIS_REV)" ]; then \
		git init -q $(BOREALIS) && \
		git -C $(BOREALIS) fetch --depth=1 https://github.com/xfangfang/borealis.git $(BOREALIS_REV) && \
		git -C $(BOREALIS) checkout --detach $(BOREALIS_REV); \
	fi

preview: borealis
	cmake -G Ninja -S . -B build/desktop
	cmake --build build/desktop --target companion -j $(JOBS)

clean:
	$(RM) -r build/nx build/desktop nxkit-companion.nro
