/*
   Copyright (c) 2026, 2026, Hopsworks and/or its affiliates.

   This program is free software; you can redistribute it and/or modify
   it under the terms of the GNU General Public License, version 2.0,
   as published by the Free Software Foundation.

   This program is designed to work with certain software (including
   but not limited to OpenSSL) that is licensed under separate terms,
   as designated in a particular file or component or in included license
   documentation.  The authors of MySQL hereby grant you an additional
   permission to link the program and your derivative works with the
   separately licensed software that they have either included with
   the program or referenced in the documentation.

   This program is distributed in the hope that it will be useful,
   but WITHOUT ANY WARRANTY; without even the implied warranty of
   MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
   GNU General Public License, version 2.0, for more details.

   You should have received a copy of the GNU General Public License
   along with this program; if not, write to the Free Software
   Foundation, Inc., 51 Franklin St, Fifth Floor, Boston, MA 02110-1301  USA
*/

package sources

// Every statement the collector account runs is here. README.md lists the
// grants they need, and the cluster check runs each of them with just those.
//
// Columns are named, never *, because a rolling upgrade can add some.
var Queries = map[string]string{
	"config_nodes": `SELECT node_id, node_type, IFNULL(node_hostname, '') FROM ndbinfo.config_nodes`,
	"nodes":        `SELECT node_id, uptime, status, start_phase FROM ndbinfo.nodes`,
	"processes": `SELECT node_id, node_type, node_version, process_name, IFNULL(service_URI, '')
		FROM ndbinfo.processes`,
	"membership": `SELECT node_id, group_id, arbitrator, arb_state, arb_connected = 'Yes', president
		FROM ndbinfo.membership`,
	"memoryusage": `SELECT node_id, memory_type, used, total FROM ndbinfo.memoryusage`,
	"resources":   `SELECT node_id, resource_name, reserved, used, max FROM ndbinfo.resources`,
	"logspaces":   `SELECT node_id, log_type, log_part, total, used FROM ndbinfo.logspaces`,
	"counters": `SELECT node_id, counter_name, SUM(val) FROM ndbinfo.counters
		WHERE block_name = 'DBTC' AND counter_name IN
		('READS', 'WRITES', 'COMMITS', 'ABORTS', 'TABLE_SCANS', 'RANGE_SCANS')
		GROUP BY node_id, counter_name`,
	"cpustat": `SELECT c.node_id, c.thr_no, t.thread_name, c.OS_user, c.OS_system,
		c.thread_exec, c.thread_send, c.thread_buffer_full
		FROM ndbinfo.cpustat c JOIN ndbinfo.threads t USING (node_id, thr_no)`,
	"transporters": `SELECT node_id, remote_node_id, status, IFNULL(remote_address, ''),
		bytes_sent, bytes_received, connect_count, overloaded, overload_count,
		slowdown_count, encrypted FROM ndbinfo.transporters`,
	"diskpagebuffer": `SELECT node_id, SUM(pages_read), SUM(pages_written),
		SUM(page_requests_direct_return), SUM(page_requests_wait_queue),
		SUM(page_requests_wait_io), SUM(log_waits) FROM ndbinfo.diskpagebuffer GROUP BY node_id`,
	"restart_info": `SELECT node_id, node_restart_status, node_restart_status_int, total_restart_secs
		FROM ndbinfo.restart_info`,
	"table_distribution_status": `SELECT tab_lcp_status, COUNT(*)
		FROM ndbinfo.table_distribution_status GROUP BY tab_lcp_status`,
	"certificates": `SELECT Node_id, Name, Expires FROM ndbinfo.certificates`,

	"global_status": `SELECT VARIABLE_NAME, VARIABLE_VALUE FROM performance_schema.global_status
		WHERE VARIABLE_NAME IN ('Uptime', 'Threads_connected', 'Threads_running', 'Questions')`,
	"version":            `SELECT @@version`,
	"performance_schema": `SELECT @@performance_schema`,
	"statements": `SELECT IFNULL(SCHEMA_NAME, ''), IFNULL(DIGEST, ''), IFNULL(LEFT(DIGEST_TEXT, 4000), ''),
		COUNT_STAR, SUM_TIMER_WAIT / 1e9, MAX_TIMER_WAIT / 1e9, SUM_ROWS_EXAMINED, SUM_ROWS_SENT,
		SUM_ROWS_AFFECTED, SUM_ERRORS, UNIX_TIMESTAMP(FIRST_SEEN), UNIX_TIMESTAMP(LAST_SEEN)
		FROM performance_schema.events_statements_summary_by_digest
		ORDER BY SUM_TIMER_WAIT DESC LIMIT 500`,
	"statements_total": `SELECT COUNT(DIGEST), IFNULL(SUM(IF(DIGEST IS NULL, COUNT_STAR, 0)), 0),
		IFNULL(MIN(UNIX_TIMESTAMP(FIRST_SEEN)), 0)
		FROM performance_schema.events_statements_summary_by_digest`,

	"table_memory_usage": `SELECT database_name, table_name, in_memory_bytes, free_in_memory_bytes,
		disk_memory_bytes FROM ndbinfo.table_memory_usage`,
	// The view database_memory_usage adds up the node groups. A quota is
	// for each data node, and the nodes of a group store the same.
	"database_usage": "SELECT m.database_name, u.nodegroup_id, SUM(u.memory), SUM(u.disk) FROM" +
		" (SELECT table_id, fragment_num, nodegroup_id, MAX(in_memory_bytes) memory, MAX(disk_memory_bytes) disk" +
		" FROM ndbinfo.`ndb$table_memory_usage` GROUP BY table_id, fragment_num, nodegroup_id) u" +
		" JOIN ndbinfo.`ndb$table_map` m ON m.table_id = u.table_id GROUP BY m.database_name, u.nodegroup_id",
	// 687 is ActivateRateLimits
	"config_values":    `SELECT node_id, config_value FROM ndbinfo.config_values WHERE config_param = 687`,
	"user_rate_limits": `SELECT @@global.ndb_user_rate_limits`,
	"table_info": `SELECT table_id, read_backup, fully_replicated, storage_type, partition_balance
		FROM ndbinfo.table_info`,
	// 1 and 2 are system and user tables
	"dict_obj_info": `SELECT id, fq_name FROM ndbinfo.dict_obj_info WHERE type IN (1, 2)`,
	"table_fragments": `SELECT table_id, partition_id, fragment_id, current_primary, num_alive_replicas
		FROM ndbinfo.table_fragments`,
	"operations_per_fragment": `SELECT node_id, block_instance, table_id, fragment_num, fq_name,
		IFNULL(parent_fq_name, ''), type, tot_key_reads, tot_key_inserts, tot_key_updates,
		tot_key_writes, tot_key_deletes, tot_frag_scans, tot_scan_rows_examined,
		tot_scan_rows_returned, tot_key_bytes_returned, tot_key_refs, tot_commits
		FROM ndbinfo.operations_per_fragment`,
	"cluster_transactions": `SELECT node_id, block_instance, LOWER(HEX(transid)), state, count_operations,
		outstanding_operations, inactive_seconds, client_node_id
		FROM ndbinfo.cluster_transactions ORDER BY inactive_seconds DESC LIMIT 1001`,
	"cluster_locks": `SELECT node_id, block_instance, tableid, fragmentid, LOWER(HEX(rowid)),
		LOWER(HEX(transid)), mode, state, op, duration_millis, lock_num,
		IF(waiting_for = 0xffffff00, 0, IFNULL(waiting_for, 0))
		FROM ndbinfo.cluster_locks LIMIT 5001`,
}
