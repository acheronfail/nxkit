.DEFAULT_GOAL := all
include $(DEVKITPRO)/libnx/switch_rules

APP_TITLE := NXKit Companion
APP_AUTHOR := NXKit contributors
APP_VERSION := 1.23
TARGET := nxkit-companion
BUILD := build
SOURCES := source source/open-dbi/install source/open-dbi/http source/open-dbi/crypto
ARCH := -march=armv8-a+crc+crypto -mtune=cortex-a57 -mtp=soft -fPIE
CXXFLAGS := -O2 -Wall -Wextra -std=gnu++17 -fno-rtti -fno-exceptions -ffunction-sections $(ARCH) $(INCLUDE)
LDFLAGS := -specs=$(DEVKITPRO)/libnx/switch.specs $(ARCH) -Wl,--gc-sections
LIBS := -lzstd -lcurl -lz -lnx

ifneq ($(BUILD),$(notdir $(CURDIR)))
export OUTPUT := $(CURDIR)/$(TARGET)
export VPATH := $(addprefix $(CURDIR)/,$(SOURCES))
export INCLUDE := -I$(CURDIR)/source -isystem $(LIBNX)/include -isystem $(PORTLIBS)/include
export LIBPATHS := -L$(PORTLIBS)/lib -L$(LIBNX)/lib
export OFILES := $(notdir $(patsubst %.cpp,%.o,$(wildcard $(addsuffix /*.cpp,$(SOURCES)))))
export LD := $(CXX)
export APP_ICON := $(CURDIR)/icon.jpg
export NROFLAGS := --icon=$(APP_ICON) --nacp=$(OUTPUT).nacp

.PHONY: all clean
all:
	@mkdir -p $(BUILD)
	@$(MAKE) -C $(BUILD) -f $(CURDIR)/Makefile

clean:
	@rm -rf $(BUILD) $(TARGET).elf $(TARGET).nacp $(TARGET).nro
else
all: $(OUTPUT).nro
$(OUTPUT).nacp: $(CURDIR)/../Makefile
$(OUTPUT).nro: $(OUTPUT).elf $(OUTPUT).nacp $(APP_ICON)
$(OUTPUT).elf: $(OFILES)
-include $(OFILES:.o=.d)
endif
