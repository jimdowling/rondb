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

VERSION ?= $(shell . ../../MYSQL_VERSION && echo $$MYSQL_VERSION_MAJOR.$$MYSQL_VERSION_MINOR.$$MYSQL_VERSION_PATCH)
IMAGE ?= hopsworks/rondb-dashboard:$(VERSION)

.PHONY: build ui test image demo

build: ui
	CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=$(VERSION)" -o rondb-dashboard .

ui:
	pnpm --dir ui install --frozen-lockfile
	pnpm --dir ui build

test:
	go vet ./...
	go test ./...
	pnpm --dir ui test

image:
	docker build --build-arg VERSION=$(VERSION) -t $(IMAGE) .

demo: build
	./rondb-dashboard --demo degraded
