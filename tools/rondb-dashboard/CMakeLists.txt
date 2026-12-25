# Copyright (c) 2026, 2026, Hopsworks and/or its affiliates.
#
# This program is free software; you can redistribute it and/or modify
# it under the terms of the GNU General Public License, version 2.0,
# as published by the Free Software Foundation.
#
# This program is designed to work with certain software (including
# but not limited to OpenSSL) that is licensed under separate terms,
# as designated in a particular file or component or in included license
# documentation.  The authors of MySQL hereby grant you an additional
# permission to link the program and your derivative works with the
# separately licensed software that they have either included with
# the program or referenced in the documentation.
#
# This program is distributed in the hope that it will be useful,
# but WITHOUT ANY WARRANTY; without even the implied warranty of
# MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
# GNU General Public License, version 2.0, for more details.
#
# You should have received a copy of the GNU General Public License
# along with this program; if not, write to the Free Software
# Foundation, Inc., 51 Franklin St, Fifth Floor, Boston, MA 02110-1301  USA

# rondb-dashboard: a web UI for a RonDB cluster, one Go binary with the UI in it.
# Only added to the build with -DWITH_RONDB_DASHBOARD=ON (tools/CMakeLists.txt).

find_program(GO_EXECUTABLE go)
find_program(PNPM_EXECUTABLE pnpm)
if(NOT GO_EXECUTABLE OR NOT PNPM_EXECUTABLE)
  message(FATAL_ERROR "WITH_RONDB_DASHBOARD needs go and pnpm (with Node.js)")
endif()

set(RONDB_DASHBOARD_BINARY "${CMAKE_CURRENT_BINARY_DIR}/rondb-dashboard")

# go:embed reads ui/dist below the source directory, so the UI is built there.
add_custom_target(rondb-dashboard ALL
  COMMAND ${PNPM_EXECUTABLE} --dir ui install --frozen-lockfile
  COMMAND ${PNPM_EXECUTABLE} --dir ui build
  COMMAND ${CMAKE_COMMAND} -E env CGO_ENABLED=0 GOFLAGS=-mod=readonly
          ${GO_EXECUTABLE} build -trimpath
            -ldflags "-s -w -X main.version=${MYSQL_VERSION_MAJOR}.${MYSQL_VERSION_MINOR}.${MYSQL_VERSION_PATCH}"
            -o ${RONDB_DASHBOARD_BINARY} .
  WORKING_DIRECTORY ${CMAKE_CURRENT_SOURCE_DIR}
  COMMENT "Building rondb-dashboard"
  VERBATIM
)

install(PROGRAMS ${RONDB_DASHBOARD_BINARY}
  DESTINATION ${INSTALL_BINDIR}
  COMPONENT Server
)
