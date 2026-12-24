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

#include "table_schema.hpp"

#include "db_operations/pk/common.hpp"
#include "error_strings.h"
#include "logger.hpp"
#include "ndb_api_helper.hpp"
#include "rdrs_rondb_connection_pool.hpp"
#include "retry_handler.hpp"
#include "status.hpp"

#include <my_compiler.h>
#include <mysql/strings/m_ctype.h>
#include <rapidjson/stringbuffer.h>
#include <rapidjson/writer.h>
#include <unistd.h>

#include <algorithm>
#include <cstring>
#include <tuple>
#include <vector>

extern RDRSRonDBConnectionPool *rdrsRonDBConnectionPool;

namespace {

using Column = NdbDictionary::Column;
using Writer = rapidjson::Writer<rapidjson::StringBuffer>;

constexpr const char *kPrimary = "PRIMARY";

void write_kind(Writer &writer, const char *kind) {
  writer.Key("kind");
  writer.String(kind);
}

void write_integer(Writer &writer, unsigned bits, bool is_unsigned) {
  write_kind(writer, "integer");
  writer.Key("bits");
  writer.Uint(bits);
  writer.Key("unsigned");
  writer.Bool(is_unsigned);
}

void write_decimal(Writer &writer, const Column &column, bool is_unsigned) {
  write_kind(writer, "decimal");
  writer.Key("precision");
  writer.Int(column.getPrecision());
  writer.Key("scale");
  writer.Int(column.getScale());
  writer.Key("unsigned");
  writer.Bool(is_unsigned);
}

void write_temporal(Writer &writer, const char *kind, int fraction_digits) {
  write_kind(writer, kind);
  writer.Key("scale");
  writer.Int(fraction_digits);
}

void write_binary(Writer &writer, const Column &column) {
  write_kind(writer, "binary");
  writer.Key("length");
  writer.Int(column.getLength());
}

// False for the binary character set, which marks bytes.
bool has_character_set(const Column &column) {
  const CHARSET_INFO *cs = column.getCharset();
  return cs != nullptr && cs->number != my_charset_bin.number;
}

void write_string(Writer &writer, const Column &column) {
  const CHARSET_INFO *cs = column.getCharset();
  write_kind(writer, "string");
  writer.Key("length");
  // The dictionary has the length in bytes, which MySQL sets to the
  // declared characters times the longest character of the character set.
  writer.Uint(column.getLength() / cs->mbmaxlen);
  writer.Key("charset");
  writer.String(cs->csname);
  writer.Key("collation");
  writer.String(cs->m_coll_name);
}

void write_type(Writer &writer, const Column &column) {
  writer.StartObject();
  switch (column.getType()) {
    case Column::Tinyint:
      write_integer(writer, 8, false);
      break;
    case Column::Tinyunsigned:
      write_integer(writer, 8, true);
      break;
    case Column::Smallint:
      write_integer(writer, 16, false);
      break;
    case Column::Smallunsigned:
      write_integer(writer, 16, true);
      break;
    case Column::Mediumint:
      write_integer(writer, 24, false);
      break;
    case Column::Mediumunsigned:
      write_integer(writer, 24, true);
      break;
    case Column::Int:
      write_integer(writer, 32, false);
      break;
    case Column::Unsigned:
      write_integer(writer, 32, true);
      break;
    case Column::Bigint:
      write_integer(writer, 64, false);
      break;
    case Column::Bigunsigned:
      write_integer(writer, 64, true);
      break;
    case Column::Float:
      write_kind(writer, "float");
      break;
    case Column::Double:
      write_kind(writer, "double");
      break;
    case Column::Olddecimal:
    case Column::Decimal:
      write_decimal(writer, column, false);
      break;
    case Column::Olddecimalunsigned:
    case Column::Decimalunsigned:
      write_decimal(writer, column, true);
      break;
    case Column::Char:
      // MySQL stores ENUM and SET as a Char with the binary character set:
      // one or more bytes that hold a number.
      if (has_character_set(column)) {
        write_string(writer, column);
      } else {
        write_kind(writer, "other");
      }
      break;
    case Column::Varchar:
    case Column::Longvarchar:
      if (has_character_set(column)) {
        write_string(writer, column);
      } else {
        write_binary(writer, column);
      }
      break;
    case Column::Binary:
    case Column::Varbinary:
    case Column::Longvarbinary:
      write_binary(writer, column);
      break;
    case Column::Text:
      write_kind(writer, "text");
      break;
    case Column::Blob:
      write_kind(writer, "blob");
      break;
    case Column::Date:
      write_kind(writer, "date");
      break;
    // Time, Datetime and Timestamp are the types of MySQL before 5.6, which
    // have whole seconds. The types that followed keep the number of
    // fractional second digits as their precision.
    case Column::Time:
      write_temporal(writer, "time", 0);
      break;
    case Column::Time2:
      write_temporal(writer, "time", column.getPrecision());
      break;
    case Column::Datetime:
      write_temporal(writer, "datetime", 0);
      break;
    case Column::Datetime2:
      write_temporal(writer, "datetime", column.getPrecision());
      break;
    case Column::Timestamp:
      write_temporal(writer, "timestamp", 0);
      break;
    case Column::Timestamp2:
      write_temporal(writer, "timestamp", column.getPrecision());
      break;
    case Column::Year:
      write_kind(writer, "year");
      break;
    case Column::Bit:
      write_kind(writer, "bit");
      writer.Key("length");
      writer.Int(column.getLength());
      break;
    case Column::Undefined:
    default:
      write_kind(writer, "other");
      break;
  }
  writer.EndObject();
}

// The columns MySQL adds: the key of a table declared without a primary
// key, and the partition function value of a table with user-defined
// partitioning.
bool is_hidden(const Column &column) {
  const char *name = column.getName();
  return (strcmp(name, "$PK") == 0 && column.getPrimaryKey() &&
          column.getAutoIncrement()) ||
         strcmp(name, "$PART_FUNC_VALUE") == 0;
}

struct IndexDefinition {
  std::string name;
  std::vector<std::string> columns;
  bool ordered;
  bool unique;
};

void write_names(Writer &writer, const std::vector<std::string> &names) {
  writer.StartArray();
  for (const std::string &name : names) {
    writer.String(name.c_str(), name.size());
  }
  writer.EndArray();
}

RS_Status read_indexes(const NdbDictionary::Dictionary *dict,
                       const NdbDictionary::Table *table,
                       const std::string &place,
                       std::vector<IndexDefinition> &indexes) {
  NdbDictionary::Dictionary::List list;
  if (unlikely(dict->listIndexes(list, *table) != 0)) {
    return RS_RONDB_SERVER_ERROR(
      dict->getNdbError(),
      std::string(rdrsErrorMessage(ERROR_TABLE_METADATA_READ_FAILED)) + place);
  }
  for (unsigned i = 0; i < list.count; i++) {
    const NdbDictionary::Dictionary::List::Element &element = list.elements[i];
    const bool ordered = element.type == NdbDictionary::Object::OrderedIndex;
    if (element.state != NdbDictionary::Object::StateOnline ||
        (!ordered && element.type != NdbDictionary::Object::UniqueHashIndex)) {
      continue;
    }
    const NdbDictionary::Index *index = dict->getIndex(element.name, *table);
    if (index == nullptr) {
      const NdbError &error = dict->getNdbError();
      if (error.code == 4243 /* Index not found */) {
        // Dropped after the list was made.
        continue;
      }
      /* 241, among others: the index belongs to another incarnation of the
       * table than the cached definition. table_schema() unloads the table
       * and reads again. */
      return RS_RONDB_SERVER_ERROR(
        error,
        std::string(rdrsErrorMessage(ERROR_TABLE_METADATA_READ_FAILED)) +
        place + " Index: " + element.name);
    }
    IndexDefinition definition;
    definition.name = element.name;
    definition.ordered = ordered;
    definition.unique = !ordered;
    for (unsigned c = 0; c < index->getNoOfColumns(); c++) {
      definition.columns.push_back(index->getColumn(c)->getName());
    }
    indexes.push_back(std::move(definition));
  }
  return RS_OK;
}

/*
`key` comes in with the primary key columns in table order and leaves in the
order of the key's ordered index, if it has one. `indexes` gets an entry for
a key without one, and its final order.
*/
void add_primary_key(std::vector<std::string> &key,
                     std::vector<IndexDefinition> &indexes) {
  auto primary = std::find_if(indexes.begin(), indexes.end(),
                              [](const IndexDefinition &index) {
                                return index.ordered && index.name == kPrimary;
                              });
  if (primary == indexes.end()) {
    if (!key.empty()) {
      indexes.push_back({kPrimary, key, false, true});
    }
  } else if (primary->columns.size() == key.size() &&
             std::is_permutation(key.begin(), key.end(),
                                 primary->columns.begin())) {
    key = primary->columns;
    primary->unique = true;
  }
  // The dictionary lists indexes in no particular order.
  std::sort(indexes.begin(), indexes.end(),
            [](const IndexDefinition &a, const IndexDefinition &b) {
              const bool a_primary = a.name == kPrimary;
              const bool b_primary = b.name == kPrimary;
              if (a_primary != b_primary) {
                return a_primary;
              }
              return a.name < b.name;
            });
}

RS_Status read_schema(Ndb *ndb, const char *database, const char *table_name,
                      std::string &json) {
  const std::string place =
    std::string(" Database: ") + database + " Table: " + table_name;
  if (unlikely(ndb->setCatalogName(database) != 0)) {
    return RS_CLIENT_404_WITH_MSG_ERROR(
      std::string(rdrsErrorMessage(ERROR_DB_TABLE_NOT_EXIST)) + place);
  }
  const NdbDictionary::Dictionary *dict = ndb->getDictionary();
  ndb_dict_clear_error(dict);
  const NdbDictionary::Table *table = dict->getTable(table_name);
  if (unlikely(table == nullptr)) {
    if (unlikely(!ndb_dict_object_missing(dict->getNdbError().code))) {
      return RS_RONDB_SERVER_ERROR(
        dict->getNdbError(),
        std::string(rdrsErrorMessage(ERROR_TABLE_METADATA_READ_FAILED)) +
        place);
    }
    return RS_CLIENT_404_WITH_MSG_ERROR(
      std::string(rdrsErrorMessage(ERROR_DB_TABLE_NOT_EXIST)) + place);
  }

  std::vector<IndexDefinition> indexes;
  RS_Status status = read_indexes(dict, table, place, indexes);
  if (unlikely(status.http_code != SUCCESS)) {
    return status;
  }

  rapidjson::StringBuffer buffer;
  Writer writer(buffer);
  writer.StartObject();
  writer.Key("database");
  writer.String(database);
  writer.Key("table");
  writer.String(table_name);
  writer.Key("tableId");
  writer.Int(table->getTableId());
  writer.Key("schemaVersion");
  writer.Uint(static_cast<Uint32>(table->getObjectVersion()));

  std::vector<std::string> key;
  writer.Key("columns");
  writer.StartArray();
  for (int i = 0; i < table->getNoOfColumns(); i++) {
    const Column *column = table->getColumn(i);
    if (is_hidden(*column)) {
      continue;
    }
    if (column->getPrimaryKey()) {
      key.push_back(column->getName());
    }
    writer.StartObject();
    writer.Key("name");
    writer.String(column->getName());
    writer.Key("type");
    write_type(writer, *column);
    writer.Key("nullable");
    writer.Bool(column->getNullable());
    writer.EndObject();
  }
  writer.EndArray();

  add_primary_key(key, indexes);
  writer.Key("primaryKey");
  write_names(writer, key);
  writer.Key("indexes");
  writer.StartArray();
  for (const IndexDefinition &index : indexes) {
    writer.StartObject();
    writer.Key("name");
    writer.String(index.name.c_str(), index.name.size());
    writer.Key("columns");
    write_names(writer, index.columns);
    writer.Key("ordered");
    writer.Bool(index.ordered);
    writer.Key("unique");
    writer.Bool(index.unique);
    writer.EndObject();
  }
  writer.EndArray();

  if (table->isTTLEnabled()) {
    const Column *column = table->getColumn(table->getTTLColumnNo());
    if (unlikely(column == nullptr)) {
      return RS_SERVER_ERROR(
        std::string(rdrsErrorMessage(ERROR_TABLE_METADATA_READ_FAILED)) +
        place + " The TTL column is not a column of the table.");
    }
    writer.Key("ttl");
    writer.StartObject();
    writer.Key("seconds");
    writer.Uint(table->getTTLSec());
    writer.Key("column");
    writer.String(column->getName());
    writer.EndObject();
  }
  if (table->isRingBuffer()) {
    const Column *slot = table->getColumn(table->getRingIdxColumnNo());
    const Column *meta = table->getColumn(table->getRingMetaColumnNo());
    if (unlikely(slot == nullptr || meta == nullptr)) {
      return RS_SERVER_ERROR(
        std::string(rdrsErrorMessage(ERROR_TABLE_METADATA_READ_FAILED)) +
        place + " A ring buffer column is not a column of the table.");
    }
    writer.Key("ring");
    writer.StartObject();
    writer.Key("maxRows");
    writer.Uint(table->getRingBufferSize());
    writer.Key("slotColumn");
    writer.String(slot->getName());
    writer.Key("metaColumn");
    writer.String(meta->getName());
    writer.EndObject();
  }
  writer.EndObject();
  json.assign(buffer.GetString(), buffer.GetSize());
  return RS_OK;
}

}  // namespace

std::string column_type_json(const NdbDictionary::Column &column) {
  rapidjson::StringBuffer buffer;
  Writer writer(buffer);
  write_type(writer, column);
  return std::string(buffer.GetString(), buffer.GetSize());
}

RS_Status table_schema(const char *database, const char *table,
                       unsigned int threadIndex, std::string &json) {
  Ndb *ndb_object = nullptr;
  RS_Status status = rdrsRonDBConnectionPool->GetNdbObject(&ndb_object,
                                                           threadIndex);
  if (unlikely(status.http_code != SUCCESS)) {
    return status;
  }
  const std::string saved_database_name = ndb_object->getDatabaseName();
  DATA_OP_RETRY_HANDLER(
    status = read_schema(ndb_object, database, table, json);
    HandleSchemaErrors(ndb_object,
                       status,
                       {std::make_tuple(std::string(database),
                                        std::string(table))});
  )
  ndb_object->setDatabaseName(saved_database_name.c_str());
  rdrsRonDBConnectionPool->ReturnNdbObject(ndb_object,
                                           &status,
                                           threadIndex);
  return status;
}
