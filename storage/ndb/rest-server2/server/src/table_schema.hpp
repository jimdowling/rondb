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

#ifndef STORAGE_NDB_REST_SERVER2_SERVER_SRC_TABLE_SCHEMA_HPP_
#define STORAGE_NDB_REST_SERVER2_SERVER_SRC_TABLE_SCHEMA_HPP_

#include "rdrs_dal.h"

#include <NdbApi.hpp>
#include <string>

/*
Writes the definition of database.table to json, as the NDB dictionary has
it:

  {"database": "...", "table": "...", "tableId": 12, "schemaVersion": 1,
   "columns": [{"name": "...", "type": {"kind": "..."}, "nullable": false}],
   "primaryKey": ["..."],
   "indexes": [{"name": "PRIMARY", "columns": ["..."], "ordered": true,
                "unique": true}],
   "ttl": {"seconds": 3600, "column": "..."},
   "ring": {"maxRows": 100, "slotColumn": "...", "metaColumn": "..."}}

- columns: in table order, without the columns MySQL adds ($PK,
  $PART_FUNC_VALUE). See column_type_json() for "type".
- primaryKey: in the order of the PRIMARY KEY clause, which the dictionary
  keeps only as the column order of the key's ordered index. A key without
  one (PRIMARY KEY USING HASH) is listed in table order. Empty for a table
  declared without a primary key.
- indexes: the primary key first, as "PRIMARY", with "ordered" false when the
  key has no ordered index. Then every online ordered index and unique hash
  index under its NDB name, sorted by name, with its columns in index order.
  Only "PRIMARY" is both ordered and unique: a MySQL UNIQUE KEY k is two NDB
  indexes, the ordered "k" (absent with USING HASH) and the unique hash
  "k$unique".
- ttl: only for a table with TTL. ring: only for a ring buffer table.

A missing database or table gives the 404 a primary key read gives.

The table definition comes from the NDB API's dictionary cache, which the
data nodes invalidate when a table is altered or dropped. The list of
indexes is read from the data nodes on every call.
*/
RS_Status table_schema(const char *database, const char *table,
                       unsigned int threadIndex, std::string &json);

/*
The "type" object of a column:

  integer    bits (8, 16, 24, 32, 64), unsigned. BOOLEAN is the 8 bit
             integer MySQL stores it as.
  float, double
  decimal    precision, scale, unsigned
  string     CHAR and VARCHAR: length in characters, charset, collation
  binary     BINARY and VARBINARY: length in bytes
  text, blob the TEXT and BLOB types. JSON and GEOMETRY are blob: the
             dictionary keeps them as one.
  date, year
  time, datetime, timestamp
             scale, the number of fractional second digits
  bit        length in bits
  other      everything else, among it ENUM and SET
*/
std::string column_type_json(const NdbDictionary::Column &column);

#endif  // STORAGE_NDB_REST_SERVER2_SERVER_SRC_TABLE_SCHEMA_HPP_
