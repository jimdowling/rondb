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

#ifndef STORAGE_NDB_REST_SERVER2_SERVER_SRC_SCHEMA_CTRL_HPP_
#define STORAGE_NDB_REST_SERVER2_SERVER_SRC_SCHEMA_CTRL_HPP_

#include "rdrs_dal.h"
#include "constants.hpp"

#include <drogon/drogon.h>
#include <drogon/HttpController.h>

/*
GET /0.1.0/{db}/{table}/schema answers with the definition of a table as
JSON; table_schema.hpp has the format.

The caller needs what a primary key read of the whole row needs: with API
keys access to the whole table, with MySQL authentication SELECT on every
column. A caller without it gets the answer a refused read gets, whether or
not the table exists.
*/
class SchemaCtrl : public drogon::HttpController<SchemaCtrl> {
 public:
  METHOD_LIST_BEGIN
  ADD_METHOD_TO(SchemaCtrl::schema, SCHEMA_PATH, drogon::Get);
  METHOD_LIST_END

  static void schema(const drogon::HttpRequestPtr &req,
                     std::function<void(const drogon::HttpResponsePtr &)> &&callback,
                     const std::string_view &db, const std::string_view &table);
};

#endif  // STORAGE_NDB_REST_SERVER2_SERVER_SRC_SCHEMA_CTRL_HPP_
