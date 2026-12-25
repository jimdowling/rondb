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

#include "pkr_request.hpp"
#include "ndb_types.h"
#include "src/logger.hpp"
#include "src/rdrs_const.h"
#include "src/status.hpp"
#include "my_compiler.h"
#include "src/buffer_sizes.hpp"
#include <cstring>
#include <EventLogger.hpp>

extern EventLogger *g_eventLogger;

#if (defined(VM_TRACE) || defined(ERROR_INSERT))
//#define DEBUG_REQ 1
#endif

#ifdef DEBUG_REQ
#define DEB_REQ(...) do { g_eventLogger->info(__VA_ARGS__); } while (0)
#else
#define DEB_REQ(...) do { } while (0)
#endif


PKRRequest::PKRRequest(const RS_Buffer *request) {
  this->req = request;
  this->isInvalidOp = false;
}

Uint32 PKRRequest::OperationType() {
  return (reinterpret_cast<Uint32 *>(req->buffer))[PK_REQ_OP_TYPE_IDX];
}

Uint32 PKRRequest::Length() {
  return (reinterpret_cast<Uint32 *>(req->buffer))[PK_REQ_LENGTH_IDX];
}

Uint32 PKRRequest::Capacity() {
  return (reinterpret_cast<Uint32 *>(req->buffer))[PK_REQ_CAPACITY_IDX];
}

const char *PKRRequest::DB() {
  Uint32 dbOffset = (reinterpret_cast<Uint32 *>(req->buffer))[PK_REQ_DB_IDX];
  return req->buffer + dbOffset + 4;
}

const char *PKRRequest::Table() {
  Uint32 tableOffset =
    (reinterpret_cast<Uint32 *>(req->buffer))[PK_REQ_TABLE_IDX];
  return req->buffer + tableOffset + 4;
}

Uint32 PKRRequest::PKColumnsCount() {
  Uint32 offset = (reinterpret_cast<Uint32 *>(req->buffer))[PK_REQ_PK_COLS_IDX];
  Uint32 count  =
    (reinterpret_cast<Uint32 *>(req->buffer))[offset / ADDRESS_SIZE];
  return count;
}

Uint32 PKRRequest::PKTupleOffset(const int n) {
  // [count][kv offset1]...[kv offset n] [k offset][v offset] [ bytes ... ]
  // [k offset][v offset]...
  //                                      ^
  //          ............................|                                 ^
  //                         ...............................................|
  //
  Uint32 offset =
    (reinterpret_cast<Uint32 *>(req->buffer))[PK_REQ_PK_COLS_IDX];
  // +1 for count
  Uint32 kvOffset =
    (reinterpret_cast<Uint32 *>(req->buffer))[(offset / ADDRESS_SIZE) + 1 + n];
  return kvOffset;
}

const char *PKRRequest::PKName(Uint32 index) {
  Uint32 kvOffset = PKTupleOffset(index);
  Uint32 kOffset  = (reinterpret_cast<Uint32 *>(req->buffer))[kvOffset / 4];
  return req->buffer + kOffset + ADDRESS_SIZE;
}

Uint32 PKRRequest::PKNameLen(Uint32 index) {
  Uint32 kvOffset = PKTupleOffset(index);
  Uint32 kOffset  = (reinterpret_cast<Uint32 *>(req->buffer))[kvOffset / 4];
  const char *ptr = req->buffer + kOffset;
  const Uint32 *len_ptr = reinterpret_cast<const Uint32*>(ptr);
  return *len_ptr;
}

const char *PKRRequest::PKValueCStr(Uint32 index) {
  Uint32 kvOffset = PKTupleOffset(index);
  Uint32 vOffset  =
    (reinterpret_cast<Uint32 *>(req->buffer))[(kvOffset / 4) + 1];
  // skip first 4 bytes that contain size of string
  return req->buffer + vOffset + 4;
}

/*
  PKValueLen refers to data without prepended length bytes.
  The length bytes are only native to RonDB.
*/
Uint32 PKRRequest::PKValueLen(Uint32 index) {
  Uint32 kvOffset = PKTupleOffset(index);
  Uint32 vOffset =
    (reinterpret_cast<Uint32 *>(req->buffer))[(kvOffset / 4) + 1];
  unsigned char *data_start = (unsigned char *)req->buffer + vOffset;
  Uint32 *len_ptr = reinterpret_cast<Uint32*>(data_start);
  return *len_ptr;
}

const char *PKRRequest::ReadColumnsBase() const {
  const char *all_columns;
  memcpy(&all_columns,
         req->buffer + PK_REQ_ALL_COLS_IDX * ADDRESS_SIZE,
         sizeof(all_columns));
  return all_columns != nullptr ? all_columns : req->buffer;
}

const Uint32 *PKRRequest::ReadColumns() const {
  const char *base = ReadColumnsBase();
  if (base != req->buffer) {
    return reinterpret_cast<const Uint32 *>(base);
  }
  const Uint32 offset =
    reinterpret_cast<const Uint32 *>(base)[PK_REQ_READ_COLS_IDX];
  return offset == 0 ? nullptr
                     : reinterpret_cast<const Uint32 *>(base + offset);
}

// [count][rc offset1]...[rc offset n] [return type][length][name] ...
// where an offset leads from ReadColumnsBase() to the return type.

Uint32 PKRRequest::ReadColumnsCount() {
  const Uint32 *columns = ReadColumns();
  return columns == nullptr ? 0 : columns[0];
}

const char *PKRRequest::ReadColumnName(const Uint32 n) {
  return ReadColumnsBase() + ReadColumns()[1 + n] + (ADDRESS_SIZE * 2);
}

Uint32 PKRRequest::ReadColumnNameLen(const Uint32 n) {
  return reinterpret_cast<const Uint32 *>(ReadColumnsBase() +
                                          ReadColumns()[1 + n])[1];
}

DataReturnType PKRRequest::ReadColumnReturnType(const Uint32 n) {
  return static_cast<DataReturnType>(reinterpret_cast<const Uint32 *>(
    ReadColumnsBase() + ReadColumns()[1 + n])[0]);
}

const char *PKRRequest::OperationId() {
  Uint32 offset = (reinterpret_cast<Uint32 *>(req->buffer))[PK_REQ_OP_ID_IDX];
  if (likely(offset != 0)) {
    return req->buffer + offset + 4;
  } else {
    return nullptr;
  }
}

void PKRRequest::setAllColumns(const char *names) {
  memcpy(req->buffer + PK_REQ_ALL_COLS_IDX * ADDRESS_SIZE, &names,
         sizeof(names));
}

void PKRRequest::resetReadColumns() {
  setAllColumns(nullptr);
}

const char *all_column_names(ArenaMalloc *amalloc,
                             const NdbDictionary::Table *table) {
  const Uint32 num_columns = static_cast<Uint32>(table->getNoOfColumns());
  size_t size = (1 + num_columns) * ADDRESS_SIZE;
  for (Uint32 i = 0; i < num_columns; i++) {
    size += 2 * ADDRESS_SIZE +
            rdrs_align4(strlen(table->getColumn(i)->getName()) + 1);
  }
  char *names = static_cast<char *>(amalloc->alloc_bytes(size, ADDRESS_SIZE));
  if (unlikely(names == nullptr)) {
    return nullptr;
  }
  Uint32 *words = reinterpret_cast<Uint32 *>(names);
  words[0] = num_columns;
  Uint32 head = (1 + num_columns) * ADDRESS_SIZE;
  for (Uint32 i = 0; i < num_columns; i++) {
    const char *name = table->getColumn(i)->getName();
    const Uint32 length = static_cast<Uint32>(strlen(name));
    words[1 + i] = head;
    words[head / ADDRESS_SIZE] = DEFAULT_DRT;
    words[head / ADDRESS_SIZE + 1] = length;
    memcpy(names + head + 2 * ADDRESS_SIZE, name, length + 1);
    head += 2 * ADDRESS_SIZE + rdrs_align4(length + 1);
  }
  return names;
}

void PKRRequest::MarkInvalidOp(RS_Status error) {
  this->error = error;
  this->isInvalidOp = true;
}

RS_Status PKRRequest::GetError() {
  return this->error;
}

bool PKRRequest::IsInvalidOp() {
  return this->isInvalidOp;
}

Uint32 PKRRequest::WriteColumnsCount() {
  Uint32 offset =
    (reinterpret_cast<Uint32 *>(req->buffer))[PK_REQ_WRITE_COLS_IDX];
  if (unlikely(offset == 0)) {
    return 0;
  } else {
    Uint32 count =
      (reinterpret_cast<Uint32 *>(req->buffer))[offset / ADDRESS_SIZE];
    return count;
  }
}

Uint32 PKRRequest::WriteColumnTupleOffset(const int n) {
  // Same layout as PK columns: [count][tuple offset1]...[tuple offset n]
  // [col name offset][value offset] [bytes ...]
  Uint32 offset =
    (reinterpret_cast<Uint32 *>(req->buffer))[PK_REQ_WRITE_COLS_IDX];
  // +1 for count
  Uint32 tupleOffset =
    (reinterpret_cast<Uint32 *>(req->buffer))[(offset / ADDRESS_SIZE) + 1 + n];
  return tupleOffset;
}

const char *PKRRequest::WriteColumnName(Uint32 index) {
  Uint32 tupleOffset = WriteColumnTupleOffset(index);
  Uint32 nameOffset = (reinterpret_cast<Uint32 *>(req->buffer))[tupleOffset / 4];
  return req->buffer + nameOffset + ADDRESS_SIZE;
}

Uint32 PKRRequest::WriteColumnNameLen(Uint32 index) {
  Uint32 tupleOffset = WriteColumnTupleOffset(index);
  Uint32 nameOffset = (reinterpret_cast<Uint32 *>(req->buffer))[tupleOffset / 4];
  const char *ptr = req->buffer + nameOffset;
  const Uint32 *len_ptr = reinterpret_cast<const Uint32*>(ptr);
  return *len_ptr;
}

const char *PKRRequest::WriteColumnValueCStr(Uint32 index) {
  Uint32 tupleOffset = WriteColumnTupleOffset(index);
  Uint32 valueOffset =
    (reinterpret_cast<Uint32 *>(req->buffer))[(tupleOffset / 4) + 1];
  // skip first 4 bytes that contain size of string
  return req->buffer + valueOffset + 4;
}

Uint32 PKRRequest::WriteColumnValueLen(Uint32 index) {
  Uint32 tupleOffset = WriteColumnTupleOffset(index);
  Uint32 valueOffset =
    (reinterpret_cast<Uint32 *>(req->buffer))[(tupleOffset / 4) + 1];
  unsigned char *data_start = (unsigned char *)req->buffer + valueOffset;
  Uint32 *len_ptr = reinterpret_cast<Uint32*>(data_start);
  return *len_ptr;
}

Uint32 PKRRequest::WriteOperationType() {
  return (reinterpret_cast<Uint32 *>(req->buffer))[PK_REQ_FLAGS_IDX];
}
