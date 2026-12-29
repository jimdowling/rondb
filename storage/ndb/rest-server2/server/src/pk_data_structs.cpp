/*
 * Copyright (c) 2023, 2025, Hopsworks and/or its affiliates.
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

#include "pk_data_structs.hpp"
#include "constants.hpp"
#include "config_structs.hpp"
#include "error_strings.h"
#include "rdrs_dal.hpp"
#include <util/require.h>
#include <libbase64.h>

#include <cstring>
#include <functional>
#include <iostream>
#include <memory>
#include <EventLogger.hpp>

extern EventLogger *g_eventLogger;

std::string to_string(DataReturnType drt) {
  switch (drt) {
  case DataReturnType::DEFAULT_DRT:
    return "default";
  default:
    return "unknown";
  }
}

// Returns 0, which no identifier may contain, for a character that is cut
// off by the end of the string.
Uint32 decode_utf8_to_unicode(const std::string_view &str, size_t &i) {
  Uint32 codepoint = 0;
  const size_t left = str.size() - i;
  if ((str[i] & 0x80) == 0) {
    // 1-byte character
    codepoint = str[i];
  } else if ((str[i] & 0xE0) == 0xC0) {
    // 2-byte character
    if (left < 2) return 0;
    codepoint = (str[i] & 0x1F) << 6 | (str[i + 1] & 0x3F);
    i += 1;
  } else if ((str[i] & 0xF0) == 0xE0) {
    // 3-byte character
    if (left < 3) return 0;
    codepoint = (str[i] & 0x0F) << 12 | (str[i + 1] & 0x3F) << 6 |
                (str[i + 2] & 0x3F);
    i += 2;
  } else if ((str[i] & 0xF8) == 0xF0) {
    // 4-byte character
    if (left < 4) return 0;
    codepoint = (str[i] & 0x07) << 18 | (str[i + 1] & 0x3F) << 12 |
                (str[i + 2] & 0x3F) << 6 | (str[i + 3] & 0x3F);
    i += 3;
  }
  return codepoint;
}

RS_Status validate_db_identifier(const std::string_view &identifier) {
  if (identifier.empty()) {
    return CRS_Status(static_cast<HTTP_CODE>(
      drogon::HttpStatusCode::k400BadRequest),
        ERROR_EMPTY_IDENTIFIER, std::string(rdrsErrorMessage(ERROR_EMPTY_IDENTIFIER))).status;
  }
  if (identifier.length() > 64) {
    return CRS_Status(static_cast<HTTP_CODE>(
      drogon::HttpStatusCode::k400BadRequest),
        ERROR_IDENTIFIER_TOO_LONG, (std::string(rdrsErrorMessage(ERROR_IDENTIFIER_TOO_LONG)) + 
          ": " + std::string(identifier)).c_str()).status;
  }

  // https://dev.mysql.com/doc/refman/8.0/en/identifiers.html
  // ASCII: U+0001 .. U+007F
  // Extended: U+0080 .. U+FFFF
  // Most names are ASCII, which needs no decoding.
  size_t ascii = 0;
  while (ascii < identifier.length() &&
         static_cast<unsigned char>(identifier[ascii]) - 1U < 0x7FU) {
    ascii++;
  }
  for (size_t i = ascii; i < identifier.length(); ++i) {
    Uint32 code = decode_utf8_to_unicode(identifier, i);

    if (code < 0x01 || code > 0xFFFF) {
      return CRS_Status(static_cast<HTTP_CODE>(
        drogon::HttpStatusCode::k400BadRequest),
          ERROR_INVALID_IDENTIFIER, (std::string(rdrsErrorMessage(ERROR_INVALID_IDENTIFIER)) + 
            ": " + std::to_string(code)).c_str()) .status;
    }
  }
  return CRS_Status(static_cast<HTTP_CODE>(
    drogon::HttpStatusCode::k200OK)).status;
}

RS_Status validate_db(const std::string_view db) {
  RS_Status status = validate_db_identifier(db);
  if (unlikely(status.http_code != static_cast<HTTP_CODE>(
        drogon::HttpStatusCode::k200OK))) {
    if (status.code == ERROR_EMPTY_IDENTIFIER) {
      return CRS_Status(static_cast<HTTP_CODE>(
        drogon::HttpStatusCode::k400BadRequest),
          ERROR_MIN_DB, (std::string(rdrsErrorMessage(ERROR_MIN_DB)) + 
            ": " + std::string(db)).c_str()).status;
    }
    if (status.code == ERROR_IDENTIFIER_TOO_LONG) {
      return CRS_Status(static_cast<HTTP_CODE>(
        drogon::HttpStatusCode::k400BadRequest), 
          ERROR_MAX_DB, (std::string(rdrsErrorMessage(ERROR_MAX_DB)) + 
            ": " + std::string(db)).c_str()).status;
    }
    if (status.code == ERROR_INVALID_IDENTIFIER) {
      return CRS_Status(static_cast<HTTP_CODE>(
        drogon::HttpStatusCode::k400BadRequest),
          ERROR_INVALID_IDENTIFIER,
          "database "+ std::string(rdrsErrorMessage(ERROR_INVALID_IDENTIFIER))).status;
      }
    return CRS_Status(static_cast<HTTP_CODE>(
      drogon::HttpStatusCode::k400BadRequest),
        ERROR_INVALID_DB_NAME,
        (std::string(rdrsErrorMessage(ERROR_INVALID_DB_NAME)) + 
         "; error: " + status.message).c_str()).status;
  }
  return CRS_Status(static_cast<HTTP_CODE>(
    drogon::HttpStatusCode::k200OK)).status;
}

RS_Status validate_table(const std::string_view table) {
  RS_Status status = validate_db_identifier(table);
  if (unlikely(status.http_code != static_cast<HTTP_CODE>(
        drogon::HttpStatusCode::k200OK))) {
    if (status.code == ERROR_EMPTY_IDENTIFIER)
      return CRS_Status(static_cast<HTTP_CODE>(
        drogon::HttpStatusCode::k400BadRequest),
          ERROR_MIN_TABLE, (std::string(rdrsErrorMessage(ERROR_MIN_TABLE)) + ": " +
          std::string(table)).c_str()).status;
    if (status.code == ERROR_IDENTIFIER_TOO_LONG)
      return CRS_Status(static_cast<HTTP_CODE>(
        drogon::HttpStatusCode::k400BadRequest),
          ERROR_MAX_TABLE, (std::string(rdrsErrorMessage(ERROR_MAX_TABLE)) + ": " +
          std::string(table)).c_str()).status;
    if (status.code == ERROR_INVALID_IDENTIFIER)
      return CRS_Status(static_cast<HTTP_CODE>(
        drogon::HttpStatusCode::k400BadRequest),
          ERROR_INVALID_IDENTIFIER,
          "tablename " + std::string(rdrsErrorMessage(ERROR_INVALID_IDENTIFIER))).status;
    return CRS_Status(static_cast<HTTP_CODE>(
      drogon::HttpStatusCode::k400BadRequest),
        ERROR_INVALID_TABLE_NAME,
        (std::string(rdrsErrorMessage(ERROR_INVALID_TABLE_NAME)) + "; error: " + status.message).c_str()).status;
  }
  return CRS_Status(static_cast<HTTP_CODE>(
    drogon::HttpStatusCode::k200OK)).status;
}

RS_Status validate_column(const std::string_view column) {
  // make sure column is valid
  RS_Status status = validate_db_identifier(column);
  if (unlikely(status.http_code != static_cast<HTTP_CODE>(
        drogon::HttpStatusCode::k200OK))) {
    if (status.code == ERROR_EMPTY_IDENTIFIER)
      return CRS_Status(static_cast<HTTP_CODE>(
        drogon::HttpStatusCode::k400BadRequest),
          ERROR_EMPTY_IDENTIFIER,
          (std::string(rdrsErrorMessage(ERROR_EMPTY_IDENTIFIER)) + 
           ": " + std::string(column)).c_str()).status;
    if (status.code == ERROR_IDENTIFIER_TOO_LONG)
      return CRS_Status(static_cast<HTTP_CODE>(
        drogon::HttpStatusCode::k400BadRequest),
          ERROR_IDENTIFIER_TOO_LONG,
          (std::string(rdrsErrorMessage(ERROR_IDENTIFIER_TOO_LONG)) + 
           ": " + std::string(column)).c_str()).status;
    if (status.code == ERROR_INVALID_IDENTIFIER)
      return CRS_Status(static_cast<HTTP_CODE>(
        drogon::HttpStatusCode::k400BadRequest),
          ERROR_INVALID_IDENTIFIER,
          "column name:" + std::string(rdrsErrorMessage(ERROR_INVALID_IDENTIFIER))).status;
    return CRS_Status(static_cast<HTTP_CODE>(
      drogon::HttpStatusCode::k400BadRequest),
        ERROR_INVALID_READ_COLUMN_NAME,
        (std::string(rdrsErrorMessage(ERROR_INVALID_READ_COLUMN_NAME)) + 
         "; error: " + status.message).c_str()).status;
  }
  return CRS_Status(static_cast<HTTP_CODE>(
    drogon::HttpStatusCode::k200OK)).status;
}

RS_Status validate_operation_id(const std::string &opId) {
  Uint32 operationIdMaxSize = globalConfigs.internal.operationIdMaxSize;
  if (static_cast<Uint32>(opId.length()) > operationIdMaxSize) {
    return CRS_Status(static_cast<HTTP_CODE>(
      drogon::HttpStatusCode::k400BadRequest),
        ERROR_MAX_IDENTIFIER_LENGTH,
       (std::string(rdrsErrorMessage(ERROR_MAX_IDENTIFIER_LENGTH)) + 
        " " + std::to_string(operationIdMaxSize)).c_str()).status;
  }
  return CRS_Status(static_cast<HTTP_CODE>(
    drogon::HttpStatusCode::k200OK)).status;
}

RS_Status ValidateScanColumns(const std::vector<ScanReadColumn>& readColumns) {
  RS_Status status;
  for (auto& col : readColumns) {
    status = validate_column(col.column);
    if (unlikely(status.http_code != static_cast<HTTP_CODE>(
            drogon::HttpStatusCode::k200OK))) {
      break;
    }
  }
  return status;

}

PKReadPath::PKReadPath() : db(), table() {
}

PKReadPath::PKReadPath(const std::string_view &db,
                       const std::string_view &table) : db(db), table(table) {
}

PKReadParams::PKReadParams() : path(),
                               filters(),
                               readColumns(),
                               writeOperationType(RDRS_WRITE_OP_WRITE),
                               operationId() {
}

PKReadParams::PKReadParams(PKReadPath &path)
    : path(path), filters(), readColumns(), writeOperationType(RDRS_WRITE_OP_WRITE),
      operationId() {
}

PKReadParams::PKReadParams(const std::string_view &db,
                           const std::string_view &table)
    : path(db, table), filters(), readColumns(), writeOperationType(RDRS_WRITE_OP_WRITE),
      operationId() {
}

std::string PKReadParams::to_string() {
  std::stringstream ss;
  ss << "PKReadParams:{path:{ db:" << path.db << ",table:" << path.table
     << "},filters:[";
  for (auto &filter : filters) {
    ss << "{column:" << filter.column;
    ss << ",value with each byte separately:";
    for (auto &byte : filter.value) {
      ss << byte << " ";
    }
    ss << "},";
  }
  ss << "],readColumns:[";
  for (auto &readColumn : readColumns) {
    ss << "{column:" << readColumn.column << "},";
  }
  ss << "],operationId:" << operationId << "}";
  return ss.str();
}

RS_Status PKReadParams::validate() {
  // std::cout << "Validating PKReadParams: " << to_string() << std::endl;

  RS_Status status = validate_db(path.db);
  if (unlikely(status.http_code != static_cast<HTTP_CODE>(
        drogon::HttpStatusCode::k200OK))) {
    return status;
  }
  status = validate_table(path.table);
  if (unlikely(status.http_code != static_cast<HTTP_CODE>(
        drogon::HttpStatusCode::k200OK))) {
    return status;
  }
  status = validate_operation_id(operationId);
  if (unlikely(status.http_code != static_cast<HTTP_CODE>(
        drogon::HttpStatusCode::k200OK)))
    return CRS_Status(static_cast<HTTP_CODE>(
      drogon::HttpStatusCode::k400BadRequest),
        ERROR_INVALID_OPERATION_ID,
        (std::string(rdrsErrorMessage(ERROR_INVALID_OPERATION_ID)) + 
         "; error: " + status.message).c_str()).status;

  // make sure read columns are valid
  for (auto &readColumn : readColumns) {
    status = validate_column(readColumn.column);
    if (unlikely(status.http_code != static_cast<HTTP_CODE>(
          drogon::HttpStatusCode::k200OK))) {
      return status;
    }
  }
  // make sure filter columns are valid
  for (auto &filter : filters) {
    status = validate_column(filter.column);
    if (unlikely(status.http_code != static_cast<HTTP_CODE>(
          drogon::HttpStatusCode::k200OK))) {
      return status;
    }
  }
  status = validate_columns();
  if (unlikely(status.http_code != static_cast<HTTP_CODE>(
        drogon::HttpStatusCode::k200OK))) {
    return status;
  }
  return CRS_Status(static_cast<HTTP_CODE>(
    drogon::HttpStatusCode::k200OK)).status;
}

RS_Status PKReadParams::validate_columns(void) {
  // The filter columns are unique, the read columns are unique, and no
  // read column is a filter column. This runs for every request, so the
  // names seen are kept in an open-addressing table of their positions,
  // filters first, that is at most half full and on the stack for all but
  // the widest requests.
  const size_t num_filters = filters.size();
  const size_t total = num_filters + readColumns.size();
  auto name_of = [&](size_t position) -> std::string_view {
    return position < num_filters ? filters[position].column
                                  : readColumns[position - num_filters].column;
  };
  constexpr size_t kStackSlots = 512;
  size_t slots = 16;
  while (slots < 2 * total) {
    slots <<= 1;
  }
  Uint32 stack_table[kStackSlots];
  std::unique_ptr<Uint32[]> heap_table;
  Uint32 *table = stack_table;
  if (unlikely(slots > kStackSlots)) {
    heap_table.reset(new Uint32[slots]);
    table = heap_table.get();
  }
  memset(table, 0, slots * sizeof(Uint32));
  const size_t mask = slots - 1;
  for (size_t position = 0; position < total; position++) {
    const std::string_view name = name_of(position);
    size_t slot = std::hash<std::string_view>{}(name) & mask;
    for (; table[slot] != 0; slot = (slot + 1) & mask) {
      const size_t seen = table[slot] - 1;
      if (likely(name_of(seen) != name)) {
        continue;
      }
      if (position < num_filters) {
        return CRS_Status(static_cast<HTTP_CODE>(
          drogon::HttpStatusCode::k400BadRequest),
            ERROR_UNIQUE_FILTER,
            (std::string(rdrsErrorMessage(ERROR_UNIQUE_FILTER)) + ": " +
            std::string(name)).c_str()).status;
      }
      if (seen < num_filters) {
        return CRS_Status(static_cast<HTTP_CODE>(
          drogon::HttpStatusCode::k400BadRequest),
            ERROR_INVALID_READ_COLUMNS,
            (std::string(rdrsErrorMessage(ERROR_INVALID_READ_COLUMNS)) + ". '" +
             std::string(name) +
             "' already included in filter").c_str()).status;
      }
      return CRS_Status(static_cast<HTTP_CODE>(
        drogon::HttpStatusCode::k400BadRequest),
          ERROR_UNIQUE_READ_COLUMN,
          (std::string(rdrsErrorMessage(ERROR_UNIQUE_READ_COLUMN)) +
           ": " + std::string(name)).c_str()).status;
    }
    table[slot] = static_cast<Uint32>(position + 1);
  }
  return CRS_Status(static_cast<HTTP_CODE>(
    drogon::HttpStatusCode::k200OK)).status;
}

static inline bool json_needs_escape(unsigned char c) {
  return c < 0x20 || c == '"' || c == '\\';
}

/* Runs for every value of a reply: eight bytes at a time. The test of a word
 * has no false negatives; a false positive only takes the slower way. */
Uint32 json_escaped_len(const char *text, Uint32 len) {
  constexpr Uint64 ones = 0x0101010101010101ULL;
  constexpr Uint64 highs = 0x8080808080808080ULL;
  Uint32 i = 0;
  for (; i + 8 <= len; i += 8) {
    Uint64 word;
    memcpy(&word, text + i, 8);
    const Uint64 quote = word ^ (ones * '"');
    const Uint64 backslash = word ^ (ones * '\\');
    if (unlikely((((word - ones * 0x20) & ~word) |
                  ((quote - ones) & ~quote) |
                  ((backslash - ones) & ~backslash)) & highs)) {
      break;
    }
  }
  Uint32 escaped_len = len;
  for (; i < len; i++) {
    const unsigned char c = text[i];
    if (unlikely(json_needs_escape(c))) {
      escaped_len += (c == '"' || c == '\\') ? 1 : 5;
    }
  }
  return escaped_len;
}

char *json_escaped_copy(char *dst, const char *text, Uint32 len,
                        Uint32 escaped_len) {
  if (likely(escaped_len == len)) {
    memcpy(dst, text, len);
    return dst + len;
  }
  static const char hex[] = "0123456789abcdef";
  for (Uint32 i = 0; i < len; i++) {
    const unsigned char c = text[i];
    if (!json_needs_escape(c)) {
      *dst++ = c;
      continue;
    }
    *dst++ = '\\';
    if (c >= 0x20) {
      *dst++ = c;
      continue;
    }
    memcpy(dst, "u00", 3);
    dst[3] = hex[c >> 4];
    dst[4] = hex[c & 15];
    dst += 5;
  }
  return dst;
}

void PKReadResponseJSON::to_string_single(char *json_buf,
                                          size_t &ret_size) const {
  char *buf = json_buf;
  memcpy(buf, "{\"code\":", 8);
  buf += 8;

  char code_buf[10];
  int code_char_count = sprintf(&code_buf[0], "%d", code);
  memcpy(buf, &code_buf[0], code_char_count);
  buf += code_char_count;
  memcpy(buf, ",\"operationId\":\"", 16);
  buf += 16;

  if (opIdPtr != nullptr) {
    buf = json_escaped_copy(buf, opIdPtr, opIdLen, opIdEscapedLen);
  }
  memcpy(buf, "\",\"data\":{", 10);
  buf += 10;

  for (Uint32 i = 0; i < num_values; i++) {
    if (i != 0) {
      *buf = ',';
      buf++;
    }
    *buf = '\n';
    buf++;
    *buf = '\"';
    buf++;
    ResultView res_view = result_view[i];
    buf = json_escaped_copy(buf, res_view.name_ptr, res_view.name_len,
                            res_view.name_escaped_len);
    *buf = '\"';
    buf++;
    *buf = ':';
    buf++;
    if (res_view.quoted_flag) {
      *buf = '\"';
      buf++;
    }
    if (res_view.data_type == RDRS_BINARY_DATATYPE ||
        res_view.data_type == RDRS_BIT_DATATYPE) {
      /* The JSON buffer was sized for the encoded value: encode straight
       * into it, contiguous or segmented (RONDB-1144). */
      buf += encodeValueBase64(i, buf);
    } else {
      copyValue(i, buf);
      buf += res_view.value_len;
    }
    if (res_view.quoted_flag) {
      *buf = '\"';
      buf++;
    }
  }
  memcpy(buf, "\n}}", 3);
  buf += 3;
  *buf = '\0';
  size_t ret = (size_t)(buf - json_buf);
  ret_size = ret;
}

// Indent the JSON string by `indent` spaces.
char* PKReadResponseJSON::to_string_batch(char *buf) const {

  memcpy(buf, "{\"code\":", 8);
  buf += 8;

  char code_buf[10];
  int code_char_count = sprintf(&code_buf[0], "%d", code);
  memcpy(buf, &code_buf[0], code_char_count);
  buf += code_char_count;

  if (unlikely(messagePtr != nullptr)) {
    memcpy(buf, ",\"message\":\"", 12);
    buf += 12;
    buf = json_escaped_copy(buf, messagePtr, messageLen, messageEscapedLen);
    *buf = '\"';
    buf++;
  }

  memcpy(buf, ",\"body\":{\"operationId\":\"", 24);
  buf += 24;
  if (opIdPtr != nullptr) {
    buf = json_escaped_copy(buf, opIdPtr, opIdLen, opIdEscapedLen);
  }
  memcpy(buf, "\",\"data\":{", 10);
  buf += 10;
  if (code == drogon::HttpStatusCode::k200OK) {
    for (Uint32 i = 0; i < num_values; i++) {
      if (i != 0) {
        *buf = ',';
        buf++;
      }
      ResultView res_view = result_view[i];
      *buf = '\n';
      buf++;
      *buf = '\"';
      buf++;
      buf = json_escaped_copy(buf, res_view.name_ptr, res_view.name_len,
                              res_view.name_escaped_len);
      *buf = '\"';
      buf++;
      *buf = ':';
      buf++;
      if (res_view.quoted_flag) {
        *buf = '\"';
        buf++;
      }
      if (res_view.data_type == RDRS_BINARY_DATATYPE ||
          res_view.data_type == RDRS_BIT_DATATYPE) {
        buf += encodeValueBase64(i, buf);
      } else {
        copyValue(i, buf);
        buf += res_view.value_len;
      }
      if (res_view.quoted_flag) {
        *buf = '\"';
        buf++;
      }
    }
  }
  memcpy(buf, "\n}}}", 4);
  buf += 4;
  return buf;
}

void PKReadResponseJSON::batch_to_string(
  const std::vector<PKReadResponseJSON> &responses,
  char *json_buf,
  size_t &ret_size) {

  char *buf = json_buf; 
  memcpy(buf, "{\"result\":[", 11);
  buf+= 11;
  bool first = true;
  for (auto &response : responses) {
    if (!first) {
      *buf = ',';
      buf++;
    }
    first = false;
    *buf = '\n';
    buf++;
    buf = response.to_string_batch(buf);
  }
  memcpy(buf, "\n]}\n", 4);
  buf += 4;
  *buf = '\0';
  ret_size = (size_t)(buf - json_buf);
}

/*** Scan read ***/
RS_Status ValidateScanFilter(const std::shared_ptr<FilterNode> filterRoot) {
  // make sure column is valid
  if (filterRoot == nullptr) {
    return CRS_Status().status;
  }

  RS_Status status;
  if (filterRoot->type != FilterNode::Type::LOGIC) {
    status = validate_column(filterRoot->column);
    return status;
  } else {
  }

  for (const auto& child : filterRoot->children) {
    status = ValidateScanFilter(child);
    if (unlikely(status.http_code != static_cast<HTTP_CODE>(
            drogon::HttpStatusCode::k200OK))) {
      break;
    }
  }
  return status;
}

RS_Status ValidateScanIndex(const IndexScanParams& index_params) {
  RS_Status status;
  status = validate_db(index_params.name);
  if (unlikely(status.http_code != static_cast<HTTP_CODE>(
          drogon::HttpStatusCode::k200OK))) {
    return status;
  }
  for (auto& column : index_params.columns) {
    status = validate_column(column);
    if (unlikely(status.http_code != static_cast<HTTP_CODE>(
            drogon::HttpStatusCode::k200OK))) {
      break;
    }
  }
  return status;
}

ScanReadParams::ScanReadParams(std::string_view db_view,
                               std::string_view table_view)
  : path(db_view, table_view),
    filterRoot(nullptr),
    limit(-1),
    table_rec_buffer(nullptr) {
  readColumns.clear();
}

std::string Type2String(FilterNode::Type type) {
  std::string type_string;
  switch (type) {
    case FilterNode::Type::LOGIC:
      type_string = "Logic";
      break;
    case FilterNode::Type::COMPARE:
      type_string = "Compare";
      break;
    case FilterNode::Type::IS_NULL:
      type_string = "IsNull";
      break;
    case FilterNode::Type::IS_NOT_NULL:
      type_string = "IsNotNull";
      break;
    default:
      type_string = "Unknown";
  }
  return type_string;
}

std::string Group2String(FilterNode::Group group) {
  std::string group_string;
  switch (group) {
    case FilterNode::Group::AND:
      group_string = "AND";
      break;
    case FilterNode::Group::OR:
      group_string = "OR";
      break;
    case FilterNode::Group::NAND:
      group_string = "NAND";
      break;
    case FilterNode::Group::NOR:
      group_string = "NOR";
      break;
    default:
      group_string = "UNKNOWN";
  }
  return group_string;
}

std::string Condition2String(FilterNode::Condition cond) {
  std::string cond_string;
  switch (cond) {
    case FilterNode::Condition::COND_LE:
      cond_string = "LE";
      break;
    case FilterNode::Condition::COND_LT:
      cond_string = "LT";
      break;
    case FilterNode::Condition::COND_GE:
      cond_string = "GE";
      break;
    case FilterNode::Condition::COND_GT:
      cond_string = "GT";
      break;
    case FilterNode::Condition::COND_EQ:
      cond_string = "EQ";
      break;
    case FilterNode::Condition::COND_NE:
      cond_string = "NE";
      break;
    default:
      cond_string = "UNKNOWN";
  }
  return cond_string;
}

#ifdef DEBUG_SCAN
void ScanReadParams::DumpFilters(std::shared_ptr<FilterNode>& node,
                                 int spaces) {
  if (node == nullptr) {
    return;
  }
  std::string spaces_string(spaces, ' ');

  std::string output;
  switch (node->type) {
    case FilterNode::Type::LOGIC:
      output = ("Type: " + Type2String(node->type)
                +", Group: " + Group2String(node->group));
      break;
    case FilterNode::Type::COMPARE:
      output = ("Type: " + Type2String(node->type)
                + ", Condition: " + Condition2String(node->cond)
                + ", Column: " + node->column + ", Value: " +
                node->value.ToString());
      break;
    case FilterNode::Type::IS_NULL:
    case FilterNode::Type::IS_NOT_NULL:
      output = ("Type: " + Type2String(node->type) + ", Column: " +
                node->column);
      break;
    default:
      break;
  }
  std::cout << spaces_string << output << std::endl;

  for (auto& child : node->children) {
    DumpFilters(child, spaces + 2);
  }
}

void ScanReadParams::DumpIndex() {
  if (index != std::nullopt) {
    std::cout << "name: " <<  index.value().name << std::endl;
    std::cout << "key_columns: " <<  std::endl;;
    for (auto& column : index.value().columns) {
      std::cout << "  " << column << std::endl;
    }
    std::cout << "ranges: " <<  std::endl;
    for (auto& range : index.value().ranges) {
      std::cout << "  lower bound: ";
      if (range.lower != std::nullopt) {
        std::cout << "(" << range.lower.value().inclusive << ")[";
        for (auto& node : range.lower.value().values) {
          std::cout << node.value.ToString() << " ";
        }
        std::cout << "]";
      } else {
        std::cout << "Empty";
      }
      std::cout << std::endl;

      std::cout << "  upper bound: ";
      if (range.upper != std::nullopt) {
        std::cout << "(" << range.upper.value().inclusive << ")[";
        for (auto& node : range.upper.value().values) {
          std::cout << node.value.ToString() << " ";
        }
        std::cout << "]";
      } else {
        std::cout << "Empty";
      }
      std::cout << std::endl;
    }
    std::cout << "order: ";
    switch(index.value().order) {
      case IndexScanParams::Order::NO_ORDER:
        std::cout << "no order" << std::endl;
        break;
      case IndexScanParams::Order::ASC:
        std::cout << "asc" << std::endl;
        break;
      case IndexScanParams::Order::DESC:
        std::cout << "desc" << std::endl;
        break;
      default:
        std::cout << "invalid order" << std::endl;
        break;
    }
  }
}
#else
void ScanReadParams::DumpFilters(std::shared_ptr<FilterNode>&, int) {}
void ScanReadParams::DumpIndex() {}
#endif
