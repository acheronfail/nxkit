#pragma once

#include "open-dbi/io/content_source.h"
#include <string>

namespace nxkit {

std::string storageInfo();
std::string inspectPackage(dbi::io::ContentSource& source);

}
