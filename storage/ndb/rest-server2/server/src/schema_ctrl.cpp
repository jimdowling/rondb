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

#include "schema_ctrl.hpp"
#include "api_key.hpp"
#include "config_structs.hpp"
#include "error_response.hpp"
#include "mysql_auth.hpp"
#include "pk_data_structs.hpp"
#include "table_schema.hpp"

#include <drogon/HttpTypes.h>
#include <string>
#include <vector>

void SchemaCtrl::schema(const drogon::HttpRequestPtr &req,
                        std::function<void(
                          const drogon::HttpResponsePtr &)> &&callback,
                        const std::string_view &db,
                        const std::string_view &table) {
  drogon::HttpResponsePtr resp = drogon::HttpResponse::newHttpResponse();

  size_t currentThreadIndex = drogon::app().getCurrentThreadIndex();
  if (unlikely(currentThreadIndex >= globalConfigs.rest.numThreads)) {
    resp->setBody("Too many threads");
    resp->setStatusCode(drogon::HttpStatusCode::k500InternalServerError);
    callback(resp);
    return;
  }

  RS_Status status = validate_db(db);
  if (likely(status.http_code == SUCCESS)) {
    status = validate_table(table);
  }
  if (unlikely(status.http_code != SUCCESS)) {
    resp->setBody(std::string(status.message));
    resp->setStatusCode(drogon::HttpStatusCode::k400BadRequest);
    callback(resp);
    return;
  }

  // Authenticate. No columns: the whole table, as for a read of the row.
  if (likely(globalConfigs.security.apiKey.useHopsworksAPIKeys)) {
    TableAccessRequest accessReq;
    accessReq.db = db;
    accessReq.table = table;
    status = authenticate(req->getHeader(API_KEY_NAME_LOWER_CASE),
                          std::vector<TableAccessRequest>{accessReq});
  } else if (globalConfigs.security.mySQLAuth.enable) {
    status = mysql_auth::authorize(
        req, {{db, table, mysql_auth::PRIV_SELECT, nullptr}});
  }
  if (unlikely(status.http_code != SUCCESS)) {
    resp->setBody(std::string(status.message));
    resp->setStatusCode((drogon::HttpStatusCode)status.http_code);
    callback(resp);
    return;
  }

  std::string json;
  status = table_schema(std::string(db).c_str(), std::string(table).c_str(),
                        currentThreadIndex, json);
  if (unlikely(status.http_code != SUCCESS)) {
    setErrorResponse(req, resp, status);
    callback(resp);
    return;
  }
  resp->setContentTypeCode(drogon::CT_APPLICATION_JSON);
  resp->setAllowCompression(globalConfigs.rest.useCompression);
  resp->setBody(std::move(json));
  callback(resp);
}
