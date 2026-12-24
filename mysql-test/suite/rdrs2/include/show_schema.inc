# ==== Purpose ====
#
# Print the reply of the schema call for a table of the database schema_db,
# one column and one section per line.
#
# The table id and the schema version in the reply are replaced by ID and
# VERSION when they are the ones ndbinfo has for the table. Other values stay
# as they are and so fail the test.
#
# ==== Usage ====
#
# --let $schema_curl= curl command up to the URL, the URL up to schema_db
# --let $schema_table= table
# [--let $schema_calls= number of calls, default 1]
# --source suite/rdrs2/include/show_schema.inc
#
# With $schema_calls, the call is made that many times, each on a connection
# of its own, and every different reply is printed once. The REST server
# gives its threads connections in turn and each thread has a dictionary
# cache of its own, so more calls than threads ask every cache.

if (!$schema_calls)
{
  --let $schema_calls= 1
}
--let $schema_fq_name= schema_db/def/$schema_table
--let $schema_id= `SELECT id FROM ndbinfo.dict_obj_info WHERE fq_name = '$schema_fq_name'`
--let $schema_version= `SELECT version FROM ndbinfo.dict_obj_info WHERE fq_name = '$schema_fq_name'`
--let $schema_mask= /"tableId":$schema_id,"schemaVersion":$schema_version,/"tableId":ID,"schemaVersion":VERSION,/
--replace_regex $schema_mask
--exec seq $schema_calls | xargs -I{} $schema_curl/$schema_table/schema | perl -pe 's/\]\{/]\n{/g' | sort -u | perl -pe 's/(?=\{"name":)/\n  /g; s/,(?="(primaryKey|indexes|ttl|ring)":)/,\n/g'
