/*
 * Copyright (C) 2026 Hopsworks AB
 *
 * This program is free software; you can redistribute it and/or
 * modify it under the terms of the GNU General Public License
 * as published by the Free Software Foundation; either version 2
 * of the License, or (at your option) any later version.
 *
 * This program is distributed in the hope that it will be useful,
 * but WITHOUT ANY WARRANTY; without even the implied warranty of
 * MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
 * GNU General Public License for more details.
 *
 * You should have received a copy of the GNU General Public License
 * along with this program; if not, write to the Free Software
 * Foundation, Inc., 51 Franklin Street, Fifth Floor, Boston, MA  02110-1301,
 * USA.
 */

#ifndef STORAGE_NDB_REST_SERVER2_SERVER_SRC_MYSQL_AUTH_HPP_
#define STORAGE_NDB_REST_SERVER2_SERVER_SRC_MYSQL_AUTH_HPP_

#include "rdrs_dal.h"

#include <drogon/HttpRequest.h>
#include <ndb_types.h>
#include <string_view>
#include <vector>

/*
Authentication of REST requests with a MySQL user name and password, sent as
HTTP Basic credentials, and authorization with that user's MySQL privileges
(.Security.MySQLAuth.Enable).

RDRS does not evaluate grants itself. On a cache miss it connects to the
configured MySQL server as the user, which applies the server's password,
lock and host rules, and prepares one statement per needed privilege without
executing it; the server checks table and column privileges, roles included,
when it prepares a statement. The answers are cached per user. The password
is never stored: the cache keeps a keyed hash of it under a key that exists
only in this process.

A cached answer is used as it is for CacheSoftTTLMS. After that the next
request asks the MySQL server again. If the server cannot be reached, the
cached answer is used until it is CacheHardTTLMS old; after that the request
fails. A REVOKE, a lock or a password change that the MySQL server has seen
is therefore in force after at most CacheHardTTLMS.
*/
namespace mysql_auth {

enum Privilege : Uint8 {
  PRIV_SELECT = 1,
  PRIV_INSERT = 2,
  PRIV_UPDATE = 3,
  PRIV_DELETE = 4,
};

/*
One privilege a request needs.
- PRIV_SELECT: on the listed columns, or on every column when columns is
  nullptr.
- PRIV_INSERT, PRIV_UPDATE: on the listed columns, which must be given.
- PRIV_DELETE: on the table; columns is ignored. The columns a delete filters
  on or returns need their own PRIV_SELECT entry.
The string_views must outlive the authorize call.
*/
struct Access {
  std::string_view db;
  std::string_view table;
  Privilege privilege;
  const std::vector<std::string_view> *columns = nullptr;
};

/*
start() also installs the route policy: in this mode every route of the REST
server is either authorized by its handler (the data routes), needs a user
listed in .Security.MySQLAuth.AdminUsers (TTL purge, slow scans), follows
PingRequiresAuth and HealthRequiresAuth (ping, health), is open as before
(metrics) or is refused (the feature store, and any route this file does not
know). Call it before the REST server starts.
*/
void start();
void stop();

/*
Checks the request's credentials only. Returns status 200, 401 for missing,
malformed or rejected credentials, 429 after repeated failed logins of the
user, or 503 when the MySQL server cannot be asked and nothing usable is
cached.
*/
RS_Status authenticate(const drogon::HttpRequestPtr &req);

/*
Checks the credentials and that the user holds every listed privilege. A
denial is a 401 and does not say whether the table exists. Tables in the
mysql database are always denied.
*/
RS_Status authorize(const drogon::HttpRequestPtr &req,
                    const std::vector<Access> &accesses);

}  // namespace mysql_auth

#endif  // STORAGE_NDB_REST_SERVER2_SERVER_SRC_MYSQL_AUTH_HPP_
