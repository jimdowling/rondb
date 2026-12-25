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

/*
 * RONDB-1152: request bodies that simdjson rejects in parser.iterate()
 * itself, before there is a document. Cluster-free.
 *
 * The parse error handler asked the document for the error location. After a
 * failed iterate() the document is not from this request: on a parser that
 * has not parsed anything yet its iterator is null, and one such request
 * killed the server with SIGSEGV, before authentication. Each REST thread
 * owns one parser, so a fresh parser is what the first request on a thread
 * meets.
 */

#include <gtest/gtest.h>

#include <NdbMutex.h>

#include <functional>
#include <string>
#include <vector>

#include "config_structs.hpp"
#include "json_parser.hpp"

/* Owned by main.cc in the server binary; test binaries provide their own
 * (same pattern as error_handling_test.cpp). */
NdbMutex *globalConfigsMutex = nullptr;

namespace {

/* Bodies that fail in iterate(): simdjson finds an unclosed string while
 * indexing the structure, and an empty body has nothing to index. */
const std::vector<std::string> kIterateErrors = {
  R"({"operations":[{"method":"POST","relative-url":"db)",
  R"({"filters":[{"column":"id","value":"1)",
  R"(")",
  "",
};

using Parse = std::function<RS_Status(JSONParser &,
                                      simdjson::padded_string_view)>;

const std::vector<std::pair<const char *, Parse>> kEntryPoints = {
  {"pk_parse", [](JSONParser &p, simdjson::padded_string_view body) {
     PKReadParams req;
     return p.pk_parse(body, req);
   }},
  {"batch_parse", [](JSONParser &p, simdjson::padded_string_view body) {
     std::vector<PKReadParams> req;
     return p.batch_parse(body, req);
   }},
  {"scan_parse", [](JSONParser &p, simdjson::padded_string_view body) {
     ScanReadParams req("db", "table");
     return p.scan_parse(body, req);
   }},
  {"ronsql_parse", [](JSONParser &p, simdjson::padded_string_view body) {
     RonSQLParams req;
     return p.ronsql_parse(body, req);
   }},
  {"feature_store_parse",
   [](JSONParser &p, simdjson::padded_string_view body) {
     feature_store_data_structs::FeatureStoreRequest req;
     return p.feature_store_parse(body, req);
   }},
  {"batch_feature_store_parse",
   [](JSONParser &p, simdjson::padded_string_view body) {
     feature_store_data_structs::BatchFeatureStoreRequest req;
     return p.batch_feature_store_parse(body, req);
   }},
  {"feature_store_scan_parse",
   [](JSONParser &p, simdjson::padded_string_view body) {
     feature_store_data_structs::FeatureStoreScanRequest req;
     return p.feature_store_scan_parse(body, req);
   }},
};

// What the controllers do: copy the body into the thread's buffer and parse
// it there.
RS_Status parse(JSONParser &parser, const Parse &entry,
                const std::string &body) {
  parser.copy_request(body.data(), body.size());
  return entry(parser, simdjson::padded_string_view(
    parser.get_buffer().get(), body.size(),
    globalConfigs.internal.maxHttpReqSize + simdjson::SIMDJSON_PADDING));
}

}  // namespace

TEST(JSONParser, IterateErrorOnFreshParserIsAClientError) {
  for (const auto &[name, entry] : kEntryPoints) {
    for (const std::string &body : kIterateErrors) {
      JSONParser parser;
      RS_Status status = parse(parser, entry, body);
      EXPECT_EQ(status.http_code, CLIENT_ERROR)
          << name << " on '" << body << "': " << status.message;
    }
  }
}

namespace {

// The names that each read of a batch asks for, "a,b|c": "" for every column.
std::string columns_of_batch(const std::string &body, RS_Status *status) {
  JSONParser parser;
  std::vector<PKReadParams> reads;
  *status = parse(parser,
                  [&reads](JSONParser &p, simdjson::padded_string_view json) {
                    return p.batch_parse(json, reads);
                  },
                  body);
  std::string names;
  for (size_t i = 0; i < reads.size(); i++) {
    names += i == 0 ? "" : "|";
    for (size_t k = 0; k < reads[i].readColumns.size(); k++) {
      names += k == 0 ? "" : ",";
      names += reads[i].readColumns[k].column;
    }
  }
  return names;
}

std::string read_of(const std::string &columns) {
  return R"({"method":"POST","relative-url":"db/t/pk-read","body":{)"
         R"("filters":[{"column":"id","value":1}])" + columns + "}}";
}

}  // namespace

TEST(JSONParser, ColumnsOfTheBatchAreThoseOfReadsThatNameNone) {
  const std::string none = read_of("");
  const std::string own = read_of(R"(,"readColumns":[{"column":"c"}])");
  const std::string null_list = read_of(R"(,"readColumns":null)");
  const std::string ops =
      R"("operations":[)" + none + "," + own + "," + null_list + "]";
  const std::string shared =
      R"("readColumns":[{"column":"a"},{"column":"b"}])";
  RS_Status status;
  EXPECT_EQ(columns_of_batch("{" + shared + "," + ops + "}", &status),
            "a,b|c|a,b");
  EXPECT_EQ(status.http_code, SUCCESS) << status.message;
  EXPECT_EQ(columns_of_batch("{" + ops + "," + shared + "}", &status),
            "a,b|c|a,b");
  EXPECT_EQ(status.http_code, SUCCESS) << status.message;
  for (const char *without : {"", R"(,"readColumns":[])",
                              R"(,"readColumns":null)", R"(,"other":{"a":[1]})"}) {
    EXPECT_EQ(columns_of_batch("{" + ops + without + "}", &status), "|c|");
    EXPECT_EQ(status.http_code, SUCCESS) << without << ": " << status.message;
  }
}

TEST(JSONParser, MalformedColumnsOfTheBatchAreAClientError) {
  for (const char *shared : {R"([{"column":""}])", R"([{"name":"a"}])",
                             R"(["a"])", R"("a")", R"({"column":"a"})",
                             R"([{"column":null}])", R"([{"column":1}])"}) {
    for (const bool first : {true, false}) {
      const std::string ops = R"("operations":[)" + read_of("") + "]";
      const std::string field = std::string(R"("readColumns":)") + shared;
      RS_Status status;
      columns_of_batch(first ? "{" + field + "," + ops + "}"
                             : "{" + ops + "," + field + "}", &status);
      EXPECT_EQ(status.http_code, CLIENT_ERROR) << shared;
    }
  }
}
