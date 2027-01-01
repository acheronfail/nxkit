cmake_minimum_required(VERSION 3.18)
set(CMAKE_POLICY_VERSION_MINIMUM 3.5)
set(BOREALIS_LIBRARY "${CMAKE_CURRENT_SOURCE_DIR}/build/borealis/library")
include(${BOREALIS_LIBRARY}/cmake/commonOption.cmake)
if(NOT PLATFORM_SWITCH)
    set(PLATFORM_DESKTOP ON)
    set(USE_SDL2 ON)
    set(USE_SYSTEM_SDL2 ON)
endif()
set(BRLS_RESOURCES_DIR "${CMAKE_BINARY_DIR}")
set(BRLS_UNITY_BUILD ON)
include(${BOREALIS_LIBRARY}/cmake/toolchain.cmake)
project(nxkit_companion VERSION 1.27 LANGUAGES C CXX)
set(CMAKE_CXX_STANDARD 17)
add_subdirectory(${BOREALIS_LIBRARY} borealis)

set(assets "${CMAKE_BINARY_DIR}/resources")
file(COPY build/borealis/resources/i18n build/borealis/resources/material DESTINATION "${assets}")
configure_file(../go/resources/nxkit-icon-subtle-256.png "${assets}/nxkit.png" COPYONLY)
file(COPY build/borealis/LICENSE build/borealis/NOTICE DESTINATION "${assets}/licenses/borealis")

add_library(companion_ui STATIC source/ui.cpp source/screens.cpp source/payload_catalog.cpp source/rcm_payload.cpp)
target_include_directories(companion_ui PUBLIC source)
target_include_directories(companion_ui SYSTEM PUBLIC $<TARGET_PROPERTY:borealis,INTERFACE_INCLUDE_DIRECTORIES>)
target_link_libraries(companion_ui PUBLIC borealis)
target_compile_options(companion_ui PRIVATE -Wall -Wextra)
target_compile_definitions(companion_ui PUBLIC NXKIT_VERSION="${PROJECT_VERSION}")

if(PLATFORM_SWITCH)
    file(GLOB backend CONFIGURE_DEPENDS source/open-dbi/*/*.cpp)
    add_executable(companion source/main.cpp source/catalog.cpp source/diagnostics.cpp
        source/discovery.cpp source/rollback.cpp source/save_backup.cpp source/sd_copy.cpp source/rcm_inject.cpp
        source/storage_info.cpp source/usb_bulk.cpp source/usb_client.cpp ${backend})
    target_link_libraries(companion PRIVATE companion_ui zstd curl z nx)
    target_link_options(companion PRIVATE -Wl,--gc-sections)
    add_custom_target(nro ALL
        COMMAND ${NX_NACPTOOL_EXE} --create "NXKit Companion" "NXKit contributors" ${PROJECT_VERSION} companion.nacp
        COMMAND ${NX_ELF2NRO_EXE} $<TARGET_FILE:companion> "${CMAKE_CURRENT_SOURCE_DIR}/nxkit-companion.nro"
            --icon=${CMAKE_CURRENT_SOURCE_DIR}/icon.jpg --nacp=companion.nacp --romfsdir=${assets}
        DEPENDS companion VERBATIM)
else()
    file(COPY build/borealis/resources/font DESTINATION "${assets}")
    add_executable(companion preview/main.cpp)
    target_link_libraries(companion PRIVATE companion_ui)
    add_executable(test_ui EXCLUDE_FROM_ALL tests/ui.cpp)
    target_compile_options(test_ui PRIVATE -UNDEBUG)
    target_link_libraries(test_ui PRIVATE companion_ui)
endif()
target_compile_options(companion PRIVATE -Wall -Wextra)
