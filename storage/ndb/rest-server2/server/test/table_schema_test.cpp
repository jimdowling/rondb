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
 * The "type" object the schema call writes for every NDB column type,
 * among them the types a table made by the MySQL server of today never has:
 * the temporal types without fractional seconds and the old decimals.
 * Cluster-free.
 */

#include <gtest/gtest.h>

#include <NdbApi.hpp>
#include <NdbMutex.h>
#include <mysql/strings/m_ctype.h>

#include <string>

#include "table_schema.hpp"

/* Owned by main.cc in the server binary; test binaries provide their own
 * (same pattern as error_handling_test.cpp). */
NdbMutex *globalConfigsMutex = nullptr;

namespace {

using Column = NdbDictionary::Column;

std::string plain(Column::Type type) {
  Column column("c");
  column.setType(type);
  return column_type_json(column);
}

/* length is what the dictionary keeps: bytes, or bits for a Bit. */
std::string sized(Column::Type type, int length, CHARSET_INFO *cs = nullptr) {
  Column column("c");
  column.setType(type);
  column.setLength(length);
  if (cs != nullptr) {
    column.setCharset(cs);
  }
  return column_type_json(column);
}

std::string decimal(Column::Type type, int precision, int scale) {
  Column column("c");
  column.setType(type);
  column.setPrecision(precision);
  column.setScale(scale);
  return column_type_json(column);
}

std::string fractional(Column::Type type, int digits) {
  Column column("c");
  column.setType(type);
  column.setPrecision(digits);
  return column_type_json(column);
}

TEST(TableSchemaType, Integers) {
  EXPECT_EQ(plain(Column::Tinyint),
            R"({"kind":"integer","bits":8,"unsigned":false})");
  EXPECT_EQ(plain(Column::Tinyunsigned),
            R"({"kind":"integer","bits":8,"unsigned":true})");
  EXPECT_EQ(plain(Column::Smallint),
            R"({"kind":"integer","bits":16,"unsigned":false})");
  EXPECT_EQ(plain(Column::Smallunsigned),
            R"({"kind":"integer","bits":16,"unsigned":true})");
  EXPECT_EQ(plain(Column::Mediumint),
            R"({"kind":"integer","bits":24,"unsigned":false})");
  EXPECT_EQ(plain(Column::Mediumunsigned),
            R"({"kind":"integer","bits":24,"unsigned":true})");
  EXPECT_EQ(plain(Column::Int),
            R"({"kind":"integer","bits":32,"unsigned":false})");
  EXPECT_EQ(plain(Column::Unsigned),
            R"({"kind":"integer","bits":32,"unsigned":true})");
  EXPECT_EQ(plain(Column::Bigint),
            R"({"kind":"integer","bits":64,"unsigned":false})");
  EXPECT_EQ(plain(Column::Bigunsigned),
            R"({"kind":"integer","bits":64,"unsigned":true})");
}

TEST(TableSchemaType, FloatingPoint) {
  EXPECT_EQ(plain(Column::Float), R"({"kind":"float"})");
  EXPECT_EQ(plain(Column::Double), R"({"kind":"double"})");
}

TEST(TableSchemaType, Decimals) {
  EXPECT_EQ(decimal(Column::Decimal, 12, 3),
            R"({"kind":"decimal","precision":12,"scale":3,"unsigned":false})");
  EXPECT_EQ(decimal(Column::Decimalunsigned, 65, 30),
            R"({"kind":"decimal","precision":65,"scale":30,"unsigned":true})");
  EXPECT_EQ(decimal(Column::Olddecimal, 10, 0),
            R"({"kind":"decimal","precision":10,"scale":0,"unsigned":false})");
  EXPECT_EQ(decimal(Column::Olddecimalunsigned, 8, 2),
            R"({"kind":"decimal","precision":8,"scale":2,"unsigned":true})");
}

TEST(TableSchemaType, StringLengthIsInCharacters) {
  EXPECT_EQ(sized(Column::Char, 10, &my_charset_latin1),
            R"({"kind":"string","length":10,"charset":"latin1",)"
            R"("collation":"latin1_swedish_ci"})");
  EXPECT_EQ(sized(Column::Char, 40, &my_charset_utf8mb4_0900_ai_ci),
            R"({"kind":"string","length":10,"charset":"utf8mb4",)"
            R"("collation":"utf8mb4_0900_ai_ci"})");
  EXPECT_EQ(sized(Column::Varchar, 60, &my_charset_utf8mb3_general_ci),
            R"({"kind":"string","length":20,"charset":"utf8mb3",)"
            R"("collation":"utf8mb3_general_ci"})");
  EXPECT_EQ(sized(Column::Longvarchar, 4000, &my_charset_utf8mb4_bin),
            R"({"kind":"string","length":1000,"charset":"utf8mb4",)"
            R"("collation":"utf8mb4_bin"})");
}

TEST(TableSchemaType, Bytes) {
  EXPECT_EQ(sized(Column::Binary, 16), R"({"kind":"binary","length":16})");
  EXPECT_EQ(sized(Column::Varbinary, 255), R"({"kind":"binary","length":255})");
  EXPECT_EQ(sized(Column::Longvarbinary, 3000),
            R"({"kind":"binary","length":3000})");
  EXPECT_EQ(sized(Column::Varchar, 32, &my_charset_bin),
            R"({"kind":"binary","length":32})");
  EXPECT_EQ(sized(Column::Longvarchar, 300, &my_charset_bin),
            R"({"kind":"binary","length":300})");
}

/* MySQL stores ENUM and SET as a Char with the binary character set, which
 * is also what a Char has before a character set is given to it. */
TEST(TableSchemaType, CharWithoutCharacterSetIsOther) {
  EXPECT_EQ(sized(Column::Char, 1), R"({"kind":"other"})");
  EXPECT_EQ(sized(Column::Char, 2, &my_charset_bin), R"({"kind":"other"})");
}

TEST(TableSchemaType, LargeObjects) {
  EXPECT_EQ(plain(Column::Text), R"({"kind":"text"})");
  EXPECT_EQ(plain(Column::Blob), R"({"kind":"blob"})");
}

TEST(TableSchemaType, TemporalScaleIsFractionalSecondDigits) {
  EXPECT_EQ(plain(Column::Date), R"({"kind":"date"})");
  EXPECT_EQ(plain(Column::Year), R"({"kind":"year"})");
  EXPECT_EQ(plain(Column::Time), R"({"kind":"time","scale":0})");
  EXPECT_EQ(plain(Column::Datetime), R"({"kind":"datetime","scale":0})");
  EXPECT_EQ(plain(Column::Timestamp), R"({"kind":"timestamp","scale":0})");
  EXPECT_EQ(fractional(Column::Time2, 0), R"({"kind":"time","scale":0})");
  EXPECT_EQ(fractional(Column::Time2, 3), R"({"kind":"time","scale":3})");
  EXPECT_EQ(fractional(Column::Datetime2, 6),
            R"({"kind":"datetime","scale":6})");
  EXPECT_EQ(fractional(Column::Timestamp2, 6),
            R"({"kind":"timestamp","scale":6})");
}

TEST(TableSchemaType, Bit) {
  EXPECT_EQ(sized(Column::Bit, 1), R"({"kind":"bit","length":1})");
  EXPECT_EQ(sized(Column::Bit, 64), R"({"kind":"bit","length":64})");
}

TEST(TableSchemaType, Undefined) {
  EXPECT_EQ(plain(Column::Undefined), R"({"kind":"other"})");
}

}  // namespace
