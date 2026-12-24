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

#include "mysql_auth.hpp"

#include "config_structs.hpp"
#include "constants.hpp"
#include "error_response.hpp"
#include "logger.hpp"
#include "rdrs_dal.hpp"

#include <drogon/HttpAppFramework.h>
#include <drogon/utils/Utilities.h>
#include <errmsg.h>
#include <mysql.h>
#include <mysqld_error.h>
#include <openssl/crypto.h>
#include <openssl/evp.h>
#include <openssl/hmac.h>
#include <openssl/rand.h>

#include <algorithm>
#include <array>
#include <atomic>
#include <chrono>
#include <cstring>
#include <memory>
#include <mutex>
#include <set>
#include <shared_mutex>
#include <string>
#include <unordered_map>

namespace mysql_auth {

namespace {

// MySQL user names are at most 32 characters; the limits keep a hostile
// header from costing memory or a long hash.
constexpr size_t kMaxUserBytes = 128;
constexpr size_t kMaxPasswordBytes = 1024;
// After a failed connection attempt the server is not tried again for this
// long, so that an outage does not hold every request for the timeout.
constexpr Int64 kRetryServerAfterMS = 1000;
// Bounds on what one process remembers.
constexpr size_t kMaxDecisionsPerUser = 4096;
constexpr size_t kMaxFailureRecords = 100000;

using Fingerprint = std::array<unsigned char, 32>;

Int64 now_ms() {
  return std::chrono::duration_cast<std::chrono::milliseconds>(
             std::chrono::steady_clock::now().time_since_epoch())
      .count();
}

RS_Status status_of(HTTP_CODE code, const char *message) {
  return CRS_Status(code, message).status;
}

RS_Status ok() { return CRS_Status(HTTP_CODE::SUCCESS).status; }

RS_Status rejected() {
  return status_of(HTTP_CODE::AUTH_ERROR,
                   "the MySQL server did not accept the user name and password");
}

RS_Status not_authorized() {
  return status_of(HTTP_CODE::AUTH_ERROR,
                   "the user does not have the MySQL privileges this request needs");
}

RS_Status unavailable() {
  return status_of(HTTP_CODE::SERVICE_UNAVAILABLE,
                   "the MySQL server that checks credentials cannot be reached");
}

struct Decision {
  bool allowed = false;
  Int64 checked_ms = 0;
};

struct User {
  std::mutex mutex;
  Fingerprint fingerprint{};
  // When the MySQL server last accepted the password behind `fingerprint`.
  Int64 login_checked_ms = 0;
  std::unordered_map<std::string, Decision> decisions;
  // Set while one request refreshes answers that are still usable, so that
  // the others go on with the cached ones.
  std::atomic<bool> refreshing{false};
};

struct Failures {
  Int64 window_start_ms = 0;
  Uint32 count = 0;
};

struct State {
  unsigned char hmac_key[32];
  std::shared_mutex users_mutex;
  std::unordered_map<std::string, std::shared_ptr<User>> users;
  std::mutex failures_mutex;
  std::unordered_map<std::string, Failures> failures;
  std::atomic<Int64> server_unreachable_until_ms{0};
  std::set<std::string> admin_users;
};

State *g_state = nullptr;

const MySQLAuth &config() { return globalConfigs.security.mySQLAuth; }

// HTTP Basic credentials of the request. False when there are none or they
// are malformed.
bool credentials_of(const drogon::HttpRequestPtr &req, std::string *user,
                    std::string *password) {
  const std::string &header = req->getHeader("authorization");
  static const char kScheme[] = "basic ";
  constexpr size_t kSchemeLen = sizeof(kScheme) - 1;
  if (header.size() <= kSchemeLen ||
      header.size() > kSchemeLen + 2 * (kMaxUserBytes + kMaxPasswordBytes)) {
    return false;
  }
  for (size_t i = 0; i < kSchemeLen; i++) {
    if (std::tolower(static_cast<unsigned char>(header[i])) != kScheme[i]) {
      return false;
    }
  }
  std::string decoded = drogon::utils::base64Decode(
      std::string_view(header).substr(kSchemeLen));
  size_t colon = decoded.find(':');
  if (colon == std::string::npos || colon == 0 || colon > kMaxUserBytes ||
      decoded.size() - colon - 1 > kMaxPasswordBytes ||
      decoded.find('\0') != std::string::npos) {
    return false;
  }
  user->assign(decoded, 0, colon);
  password->assign(decoded, colon + 1, std::string::npos);
  OPENSSL_cleanse(decoded.data(), decoded.size());
  return true;
}

Fingerprint fingerprint_of(const std::string &user, const std::string &password) {
  // The user name is part of the message so that two users with the same
  // password do not share a fingerprint.
  std::string message = user;
  message.push_back('\0');
  message += password;
  Fingerprint out{};
  unsigned len = 0;
  HMAC(EVP_sha256(), g_state->hmac_key, sizeof(g_state->hmac_key),
       reinterpret_cast<const unsigned char *>(message.data()), message.size(),
       out.data(), &len);
  OPENSSL_cleanse(message.data(), message.size());
  return out;
}

bool same(const Fingerprint &a, const Fingerprint &b) {
  return CRYPTO_memcmp(a.data(), b.data(), a.size()) == 0;
}

void append_identifier(std::string *sql, std::string_view identifier) {
  sql->push_back('`');
  for (char c : identifier) {
    if (c == '`') {
      sql->push_back('`');
    }
    sql->push_back(c);
  }
  sql->push_back('`');
}

// The columns of an access, sorted and without repeats.
std::vector<std::string_view> columns_of(const Access &access) {
  std::vector<std::string_view> columns;
  if (access.columns != nullptr && access.privilege != PRIV_DELETE) {
    columns = *access.columns;
    std::sort(columns.begin(), columns.end());
    columns.erase(std::unique(columns.begin(), columns.end()), columns.end());
  }
  return columns;
}

std::string cache_key(const Access &access,
                      const std::vector<std::string_view> &columns) {
  std::string key;
  key.push_back(static_cast<char>('0' + access.privilege));
  key.append(access.db).push_back('\0');
  key.append(access.table).push_back('\0');
  for (std::string_view column : columns) {
    key.append(column).push_back('\0');
  }
  return key;
}

/*
A statement that needs exactly the access's privilege to be prepared. It is
never executed. Empty when the access cannot be expressed: an insert or
update without columns.
*/
std::string statement_for(const Access &access,
                          const std::vector<std::string_view> &columns) {
  std::string table;
  append_identifier(&table, access.db);
  table.push_back('.');
  append_identifier(&table, access.table);
  std::string sql;
  switch (access.privilege) {
    case PRIV_SELECT:
      sql = "SELECT ";
      if (columns.empty()) {
        sql += "*";
      }
      for (size_t i = 0; i < columns.size(); i++) {
        sql += i == 0 ? "" : ",";
        append_identifier(&sql, columns[i]);
      }
      sql += " FROM " + table;
      break;
    case PRIV_INSERT:
      if (columns.empty()) {
        return "";
      }
      sql = "INSERT INTO " + table + " (";
      for (size_t i = 0; i < columns.size(); i++) {
        sql += i == 0 ? "" : ",";
        append_identifier(&sql, columns[i]);
      }
      sql += ") VALUES (";
      for (size_t i = 0; i < columns.size(); i++) {
        sql += i == 0 ? "?" : ",?";
      }
      sql += ")";
      break;
    case PRIV_UPDATE:
      if (columns.empty()) {
        return "";
      }
      sql = "UPDATE " + table + " SET ";
      for (size_t i = 0; i < columns.size(); i++) {
        sql += i == 0 ? "" : ",";
        append_identifier(&sql, columns[i]);
        sql += "=?";
      }
      break;
    case PRIV_DELETE:
      sql = "DELETE FROM " + table;
      break;
  }
  return sql;
}

// A connection to the MySQL server as the user of the request.
class Connection {
 public:
  ~Connection() {
    if (mysql_ != nullptr) {
      mysql_close(mysql_);
    }
  }

  // Returns 0, or the error number of the failed step. Also runs `DO 1`,
  // which a login with an expired password is allowed to make but not to
  // complete.
  unsigned open(const std::string &user, const std::string &password) {
    mysql_ = mysql_init(nullptr);
    if (mysql_ == nullptr) {
      return CR_UNKNOWN_ERROR;
    }
    const MySQLAuth &c = config();
    unsigned timeout_s = std::max<unsigned>(1, (c.connectTimeoutMS + 999) / 1000);
    mysql_options(mysql_, MYSQL_OPT_CONNECT_TIMEOUT, &timeout_s);
    mysql_options(mysql_, MYSQL_OPT_READ_TIMEOUT, &timeout_s);
    mysql_options(mysql_, MYSQL_OPT_WRITE_TIMEOUT, &timeout_s);
    unsigned protocol = MYSQL_PROTOCOL_TCP;
    mysql_options(mysql_, MYSQL_OPT_PROTOCOL, &protocol);
    unsigned ssl_mode = SSL_MODE_DISABLED;
    if (c.serverTLS) {
      ssl_mode = c.serverCACertFile.empty() ? SSL_MODE_REQUIRED : SSL_MODE_VERIFY_CA;
      if (!c.serverCACertFile.empty()) {
        mysql_options(mysql_, MYSQL_OPT_SSL_CA, c.serverCACertFile.c_str());
      }
    } else {
      // Without TLS the password is sent under the server's RSA key.
      bool get_key = true;
      mysql_options(mysql_, MYSQL_OPT_GET_SERVER_PUBLIC_KEY, &get_key);
    }
    mysql_options(mysql_, MYSQL_OPT_SSL_MODE, &ssl_mode);
    if (mysql_real_connect(mysql_, c.serverHost.c_str(), user.c_str(),
                           password.c_str(), nullptr, c.serverPort, nullptr,
                           0) == nullptr) {
      return error();
    }
    if (mysql_real_query(mysql_, "DO 1", 4) != 0) {
      return error();
    }
    return 0;
  }

  // Prepares the statement and drops it again. Returns 0 or the error number.
  unsigned prepare(const std::string &sql) {
    MYSQL_STMT *statement = mysql_stmt_init(mysql_);
    if (statement == nullptr) {
      return error();
    }
    unsigned result = 0;
    if (mysql_stmt_prepare(statement, sql.data(), sql.size()) != 0) {
      result = mysql_stmt_errno(statement);
      result = result == 0 ? CR_UNKNOWN_ERROR : result;
    }
    mysql_stmt_close(statement);
    return result;
  }

  std::string message() const { return mysql_ == nullptr ? "" : mysql_error(mysql_); }

 private:
  unsigned error() const {
    unsigned code = mysql_errno(mysql_);
    return code == 0 ? CR_UNKNOWN_ERROR : code;
  }

  MYSQL *mysql_ = nullptr;
};

// Client library errors: the server was not reached or the connection broke.
bool is_connection_error(unsigned code) { return code >= CR_MIN_ERROR && code <= CR_MAX_ERROR; }

// The server answered and refused this user or this password.
bool is_login_refusal(unsigned code) {
  switch (code) {
    case ER_ACCESS_DENIED_ERROR:
    case ER_HOST_NOT_PRIVILEGED:
    case ER_MUST_CHANGE_PASSWORD:
    case ER_MUST_CHANGE_PASSWORD_LOGIN:
    case ER_ACCOUNT_HAS_BEEN_LOCKED:
    case ER_USER_ACCESS_DENIED_FOR_USER_ACCOUNT_BLOCKED_BY_PASSWORD_LOCK:
      return true;
    default:
      return false;
  }
}

// The server could not look at the statement at all. Says nothing about
// privileges.
bool is_server_trouble(unsigned code) {
  switch (code) {
    case ER_OUTOFMEMORY:
    case ER_CON_COUNT_ERROR:
    case ER_OUT_OF_RESOURCES:
    case ER_SERVER_SHUTDOWN:
    case ER_LOCK_WAIT_TIMEOUT:
    case ER_LOCK_DEADLOCK:
    case ER_QUERY_INTERRUPTED:
      return true;
    default:
      return false;
  }
}

// The server refused to prepare the statement for lack of a privilege, or
// because the table or a column does not exist, which it reports as a lack
// of privilege to a user who may not see the table.
bool is_denial(unsigned code) {
  switch (code) {
    case ER_DBACCESS_DENIED_ERROR:
    case ER_TABLEACCESS_DENIED_ERROR:
    case ER_COLUMNACCESS_DENIED_ERROR:
    case ER_NO_SUCH_TABLE:
    case ER_BAD_DB_ERROR:
    case ER_BAD_FIELD_ERROR:
      return true;
    default:
      return false;
  }
}

std::shared_ptr<User> find_user(const std::string &name) {
  std::shared_lock<std::shared_mutex> lock(g_state->users_mutex);
  auto found = g_state->users.find(name);
  return found == g_state->users.end() ? nullptr : found->second;
}

void forget_user(const std::string &name, const std::shared_ptr<User> &entry) {
  std::unique_lock<std::shared_mutex> lock(g_state->users_mutex);
  auto found = g_state->users.find(name);
  if (found != g_state->users.end() && found->second == entry) {
    g_state->users.erase(found);
  }
}

// True when the user has had too many failed logins lately.
bool too_many_failures(const std::string &name, Int64 now) {
  std::lock_guard<std::mutex> lock(g_state->failures_mutex);
  auto found = g_state->failures.find(name);
  if (found == g_state->failures.end()) {
    return false;
  }
  if (now - found->second.window_start_ms > config().failedLoginWindowMS) {
    g_state->failures.erase(found);
    return false;
  }
  return found->second.count >= config().maxFailedLogins;
}

void count_failure(const std::string &name, Int64 now) {
  std::lock_guard<std::mutex> lock(g_state->failures_mutex);
  if (g_state->failures.size() >= kMaxFailureRecords) {
    // Names that do not exist can be invented without end. Dropping the
    // records lets every name start a new window, which is the lesser harm.
    g_state->failures.clear();
  }
  Failures &failures = g_state->failures[name];
  if (failures.count == 0 || now - failures.window_start_ms > config().failedLoginWindowMS) {
    failures.window_start_ms = now;
    failures.count = 0;
  }
  failures.count++;
}

void clear_failures(const std::string &name) {
  std::lock_guard<std::mutex> lock(g_state->failures_mutex);
  g_state->failures.erase(name);
}

struct Check {
  std::string key;
  std::string sql;
  bool have_cached = false;  // an answer no older than the hard limit
  bool fresh = false;        // an answer no older than the soft limit
  bool allowed = false;
};

/*
The common path of authenticate and authorize. `accesses` may be empty.
*/
RS_Status check(const drogon::HttpRequestPtr &req, const std::vector<Access> &accesses,
                std::string *user_out) {
  std::string user;
  std::string password;
  if (!credentials_of(req, &user, &password)) {
    return status_of(HTTP_CODE::AUTH_ERROR,
                     "send the user name and password of a MySQL user as HTTP "
                     "Basic credentials");
  }
  struct Cleanse {
    std::string &secret;
    ~Cleanse() { OPENSSL_cleanse(secret.data(), secret.size()); }
  } cleanse{password};
  if (user_out != nullptr) {
    *user_out = user;
  }

  std::vector<Check> checks;
  checks.reserve(accesses.size());
  for (const Access &access : accesses) {
    if (access.db == "mysql" || access.db.empty() || access.table.empty()) {
      return not_authorized();
    }
    std::vector<std::string_view> columns = columns_of(access);
    Check item;
    item.key = cache_key(access, columns);
    item.sql = statement_for(access, columns);
    if (item.sql.empty()) {
      return not_authorized();
    }
    checks.push_back(std::move(item));
  }

  const Int64 now = now_ms();
  const Int64 soft = config().cacheSoftTTLMS;
  const Int64 hard = config().cacheHardTTLMS;
  Fingerprint fingerprint = fingerprint_of(user, password);
  std::shared_ptr<User> entry = find_user(user);

  // What the cache says about this password and these accesses.
  bool login_cached = false;
  bool login_fresh = false;
  if (entry != nullptr) {
    std::lock_guard<std::mutex> lock(entry->mutex);
    if (same(entry->fingerprint, fingerprint)) {
      login_cached = now - entry->login_checked_ms <= hard;
      login_fresh = now - entry->login_checked_ms <= soft;
      for (Check &item : checks) {
        auto found = entry->decisions.find(item.key);
        if (found != entry->decisions.end() && now - found->second.checked_ms <= hard) {
          item.have_cached = true;
          item.fresh = now - found->second.checked_ms <= soft;
          item.allowed = found->second.allowed;
        }
      }
    }
  }
  bool all_cached = login_cached;
  bool all_fresh = login_fresh;
  for (const Check &item : checks) {
    all_cached = all_cached && item.have_cached;
    all_fresh = all_fresh && item.fresh;
  }
  auto from_cache = [&]() {
    for (const Check &item : checks) {
      if (!item.allowed) {
        return not_authorized();
      }
    }
    return ok();
  };
  if (all_fresh) {
    return from_cache();
  }

  if (!login_cached && too_many_failures(user, now)) {
    return status_of(HTTP_CODE::TOO_MANY_REQUESTS,
                     "too many failed logins for this user; try again later");
  }
  if (now < g_state->server_unreachable_until_ms.load()) {
    return all_cached ? from_cache() : unavailable();
  }
  // Answers that are only past the soft limit are refreshed by one request
  // at a time; the others use them as they are.
  struct Refreshing {
    User *user = nullptr;
    ~Refreshing() {
      if (user != nullptr) {
        user->refreshing.store(false);
      }
    }
  } refreshing;
  if (all_cached) {
    if (entry->refreshing.exchange(true)) {
      return from_cache();
    }
    refreshing.user = entry.get();
  }

  Connection connection;
  unsigned error = connection.open(user, password);
  if (is_connection_error(error)) {
    g_state->server_unreachable_until_ms.store(now + kRetryServerAfterMS);
    rdrs_logger::warn("MySQL authentication: cannot reach the MySQL server: " +
                      connection.message());
    return all_cached ? from_cache() : unavailable();
  }
  if (is_login_refusal(error)) {
    count_failure(user, now);
    if (login_cached) {
      // The password that was good is not any more.
      forget_user(user, entry);
    }
    return rejected();
  }
  if (error != 0) {
    rdrs_logger::warn("MySQL authentication: the MySQL server refused a login check with "
                      "error " + std::to_string(error) + ": " + connection.message());
    return all_cached ? from_cache() : unavailable();
  }
  clear_failures(user);

  if (entry == nullptr || !login_cached) {
    // A new user, or a new password: nothing cached under the old one is kept.
    auto fresh_entry = std::make_shared<User>();
    fresh_entry->fingerprint = fingerprint;
    fresh_entry->login_checked_ms = now;
    std::unique_lock<std::shared_mutex> lock(g_state->users_mutex);
    g_state->users[user] = fresh_entry;
    entry = fresh_entry;
  } else {
    std::lock_guard<std::mutex> lock(entry->mutex);
    entry->login_checked_ms = now;
  }

  RS_Status result = ok();
  for (Check &item : checks) {
    if (!item.fresh) {
      unsigned prepare_error = connection.prepare(item.sql);
      if (is_connection_error(prepare_error) || is_server_trouble(prepare_error)) {
        // No answer. A cached one that is still usable stands in for it.
        rdrs_logger::warn("MySQL authentication: a privilege check failed with MySQL error " +
                          std::to_string(prepare_error));
        if (!item.have_cached) {
          return unavailable();
        }
      } else {
        item.allowed = prepare_error == 0;
        if (prepare_error != 0 && !is_denial(prepare_error)) {
          // The MySQL server will not have this statement for another reason
          // than a missing privilege, such as a value for a generated
          // column. Refused, and asked again next time.
          rdrs_logger::warn("MySQL authentication: a privilege check was refused with MySQL "
                            "error " + std::to_string(prepare_error));
        } else {
          std::lock_guard<std::mutex> lock(entry->mutex);
          if (entry->decisions.size() >= kMaxDecisionsPerUser) {
            entry->decisions.clear();
          }
          entry->decisions[item.key] = Decision{item.allowed, now};
        }
      }
    }
    if (!item.allowed) {
      result = not_authorized();
    }
  }
  return result;
}

RS_Status authorize_admin(const drogon::HttpRequestPtr &req) {
  std::string user;
  RS_Status status = check(req, {}, &user);
  if (status.http_code != HTTP_CODE::SUCCESS) {
    return status;
  }
  return g_state->admin_users.count(user) != 0 ? ok() : not_authorized();
}

enum class Route {
  kHandler,  // a data route: its handler calls authorize()
  kAdmin,
  kPing,
  kHealth,
  kOpen,
  kRefused,
};

// A route pattern in lower case with its placeholders reduced to "{}", so
// that it compares equal however the server stores it.
std::string shape_of(std::string_view pattern) {
  std::string shape;
  bool inside = false;
  for (char c : pattern) {
    if (c == '{') {
      inside = true;
      shape += "{}";
    } else if (c == '}') {
      inside = false;
    } else if (!inside) {
      shape.push_back(static_cast<char>(std::tolower(static_cast<unsigned char>(c))));
    }
  }
  return shape;
}

const std::unordered_map<std::string, Route> &routes() {
  static const std::unordered_map<std::string, Route> table = [] {
    std::unordered_map<std::string, Route> t;
    auto add = [&t](Route route, std::initializer_list<const char *> patterns) {
      for (const char *pattern : patterns) {
        t[shape_of(pattern)] = route;
      }
    };
    add(Route::kHandler, {PKREAD_PATH, PKREAD_PATH_V2, BATCH_PATH, BATCH_PATH_V2,
                          BATCHWRITE_PATH, BATCHWRITE_PATH_V2, BATCHDELETE_PATH,
                          BATCHDELETE_PATH_V2, SCAN_PATH, SCHEMA_PATH, RONSQL_PATH,
                          RONSQL_PATH_V2});
    add(Route::kAdmin, {TTL_PURGE_PATH, TTL_PURGE_CONFIG_PATH, TTL_PURGE_STATUS_PATH,
                        TTL_PURGE_METRICS_PATH, TTL_PURGE_TABLES_PATH, TTL_PURGE_TABLE_PATH,
                        "/0.1.0/slow-scans"});
    add(Route::kPing, {PING_PATH, PING_PATH_V2});
    add(Route::kHealth, {HEALTH_PATH, HEALTH_PATH_V2});
    add(Route::kOpen, {PROMETHEUS_METRICS_PATH});
    return t;
  }();
  return table;
}

void route_policy(const drogon::HttpRequestPtr &req, drogon::AdviceCallback &&respond,
                  drogon::AdviceChainCallback &&pass) {
  auto found = routes().find(shape_of(req->getMatchedPathPattern()));
  Route route = found == routes().end() ? Route::kRefused : found->second;
  RS_Status status = ok();
  switch (route) {
    case Route::kOpen:
      break;
    case Route::kPing:
      status = globalConfigs.rest.pingRequiresAuth ? authenticate(req) : ok();
      break;
    case Route::kHealth:
      status = globalConfigs.rest.healthRequiresAuth ? authenticate(req) : ok();
      break;
    case Route::kHandler:
      // The handler authorizes once it has parsed the request. Checking the
      // login here keeps a data route closed even if its handler forgot to.
      status = authenticate(req);
      break;
    case Route::kAdmin:
      status = authorize_admin(req);
      break;
    case Route::kRefused:
      status = status_of(HTTP_CODE::AUTH_ERROR,
                         "this endpoint is not available with MySQL authentication");
      break;
  }
  if (status.http_code == HTTP_CODE::SUCCESS) {
    pass();
    return;
  }
  auto resp = drogon::HttpResponse::newHttpResponse();
  setErrorResponse(req, resp, status);
  if (status.http_code == HTTP_CODE::AUTH_ERROR) {
    resp->addHeader("WWW-Authenticate", "Basic realm=\"RonDB\", charset=\"UTF-8\"");
  }
  respond(resp);
}

}  // namespace

void start() {
  g_state = new State();
  if (RAND_bytes(g_state->hmac_key, sizeof(g_state->hmac_key)) != 1) {
    rdrs_logger::error("MySQL authentication: no random bytes for the cache key");
    abort();
  }
  const std::string &admins = config().adminUsers;
  size_t begin = 0;
  while (begin <= admins.size()) {
    size_t end = admins.find(',', begin);
    end = end == std::string::npos ? admins.size() : end;
    std::string name = admins.substr(begin, end - begin);
    name.erase(0, name.find_first_not_of(" \t"));
    name.erase(name.find_last_not_of(" \t") + 1);
    if (!name.empty()) {
      g_state->admin_users.insert(name);
    }
    begin = end + 1;
  }
  drogon::app().registerPreHandlingAdvice(route_policy);
}

void stop() {
  delete g_state;
  g_state = nullptr;
}

RS_Status authenticate(const drogon::HttpRequestPtr &req) { return check(req, {}, nullptr); }

RS_Status authorize(const drogon::HttpRequestPtr &req, const std::vector<Access> &accesses) {
  if (accesses.empty()) {
    // Nothing to check means the caller could not say what the request
    // touches. That must not pass as a mere login.
    return not_authorized();
  }
  return check(req, accesses, nullptr);
}

}  // namespace mysql_auth
