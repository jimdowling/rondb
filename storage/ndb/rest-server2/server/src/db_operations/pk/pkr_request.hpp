/*
 * Copyright (C) 2023, 2024 Hopsworks AB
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
 
#ifndef STORAGE_NDB_REST_SERVER2_SERVER_SRC_DB_OPERATIONS_PK_PKR_REQUEST_HPP_
#define STORAGE_NDB_REST_SERVER2_SERVER_SRC_DB_OPERATIONS_PK_PKR_REQUEST_HPP_

#include "src/rdrs_dal.h"

#include <stdint.h>
#include <ArenaMalloc.hpp>
#include <NdbApi.hpp>

class PKRRequest {
 private:
  const RS_Buffer *req;

  // Is the request bad
  bool isInvalidOp;

  // if the request is bad then `error` contains the details
  RS_Status error;

  /**
   * Start of the memory that the offsets of the read columns count from:
   * the request buffer, or the list given to setAllColumns().
   */
  const char *ReadColumnsBase() const;
  /**
   * The words of the read columns: their number, then the offset of each.
   * nullptr when the request names none.
   */
  const Uint32 *ReadColumns() const;

  /**
   * Get offset of nth primary key/value pair
   *
   * @param n nth key/value pair
   * @return offset
   */
  Uint32 PKTupleOffset(const int n);

 public:
  explicit PKRRequest(const RS_Buffer *request);

  /**
   * Opration type
   * @return Operation type
   */
  Uint32 OperationType();

  /**
   * Get length of the data
   * @return data length
   */
  Uint32 Length();

  /**
   * Get maximum capacity of the buffer
   * @return buffer capacity
   */
  Uint32 Capacity();

  /**
   * Get database name
   * @return database name
   */
  const char *DB();

  /**
   * Get table name
   * @return table name
   */
  const char *Table();

  /**
   * Get number of PK columns
   * @return number of PK Columns
   */
  Uint32 PKColumnsCount();

  /**
   * Get PK column name
   *
   * @param n index
   * @return PK column name
   */
  const char *PKName(Uint32 n);

  /**
   * Get PK column name length
   *
   * @param n index
   * @return PK column name length
   */
  Uint32 PKNameLen(Uint32 n);

  /**
   * Get length of PK column value
   *
   * @param n index
   * @return PK length of the string
   */
  Uint32 PKValueLen(Uint32 n);

  /**
   * Get PK column value.
   *
   * @param n index
   * @return PK c-string for column value
   */
  const char *PKValueCStr(Uint32 n);

  /**
   * Get number of read columns
   * @return number of read columns
   */
  Uint32 ReadColumnsCount();

  /**
   * Get read column name
   *
   * @param n index
   * @return read column name
   */
  const char *ReadColumnName(const Uint32 n);

  /**
   * Get read column name length
   *
   * @param n index
   * @return read column name length
   */
  Uint32 ReadColumnNameLen(const Uint32 n);

  /**
   * Get read column data return type
   *
   * @param n index
   * @return return data type
   */
  DataReturnType ReadColumnReturnType(const Uint32 n);

  /**
   * Get operation ID
   *
   * @return operation ID
   */
  const char *OperationId();

  /**
   * The operation is invalid. set the error
   */
  void MarkInvalidOp(RS_Status error);

  /**
   * Get the error
   */
  RS_Status GetError();

  /**
   * Is the operation invalid
   */
  bool IsInvalidOp();

  /**
   * Give a request that names no columns the names of every column, a list
   * made by all_column_names(). The request refers to it and does not own
   * it. The address is in the request buffer, so a PKRRequest made later
   * from the same buffer has the names too.
   */
  void setAllColumns(const char *names);

  /**
   * Undo setAllColumns(), so that a retried read asks for every column
   * again.
   */
  void resetReadColumns();

  /**
   * Get number of write columns
   * @return number of write columns
   */
  Uint32 WriteColumnsCount();

  /**
   * Get offset of nth write column tuple
   *
   * @param n nth column
   * @return offset
   */
  Uint32 WriteColumnTupleOffset(const int n);

  /**
   * Get write column name
   *
   * @param n index
   * @return write column name
   */
  const char *WriteColumnName(Uint32 n);

  /**
   * Get write column name length
   *
   * @param n index
   * @return write column name length
   */
  Uint32 WriteColumnNameLen(Uint32 n);

  /**
   * Get write column value
   *
   * @param n index
   * @return write column value c-string
   */
  const char *WriteColumnValueCStr(Uint32 n);

  /**
   * Get write column value length
   *
   * @param n index
   * @return write column value length
   */
  Uint32 WriteColumnValueLen(Uint32 n);

  /**
   * Get write operation type
   * @return RDRS_WRITE_OP_WRITE, RDRS_WRITE_OP_UPDATE, or RDRS_WRITE_OP_INSERT
   */
  Uint32 WriteOperationType();
};

/**
 * The names of every column of a table, laid out like the read columns of a
 * request. The operations of a batch on the same table share one list.
 *
 * @return nullptr when out of memory
 */
const char *all_column_names(ArenaMalloc *amalloc,
                             const NdbDictionary::Table *table);
#endif  // STORAGE_NDB_REST_SERVER2_SERVER_SRC_DB_OPERATIONS_PK_PKR_REQUEST_HPP_
