package config

import "strings"

// The connection string keys the drivers themselves know, at the versions go.mod pins: the only key names pgvigil
// prints from a connection string. A name outside them can be the text of a password whose ';' (SQL Server) or space
// (a PostgreSQL keyword string) was written as it is, so it is never printed; a value is never printed.
// TestDriverKeyListsHoldThePinnedDrivers reads each driver's source in the module cache and fails on a key a list
// lacks.

// mssqlKeys are go-mssqldb v1.11.2's own keys, as its parser compares them (lower case, the spaces around a name
// trimmed): msdsn/conn_str.go's key constants (L61-92) and the keys Parse reads by name, azuread/configuration.go's
// (fedauth and its identities' keys), integratedauth/auth.go's authenticator (L25) and integratedauth/krb5/krb5.go's
// krb5- keys.
var mssqlKeys = map[string]bool{
	// msdsn/conn_str.go's constants
	"database": true, "encrypt": true, "password": true, "change password": true, "user id": true, "port": true,
	"trustservercertificate": true, "certificate": true, "servercertificate": true, "tlsmin": true,
	"packet size": true, "log": true, "connection timeout": true, "hostnameincertificate": true, "keepalive": true,
	"serverspn": true, "workstation id": true, "app name": true, "applicationintent": true, "failoverpartner": true,
	"failoverport": true, "failoverpartnerspn": true, "disableretry": true, "server": true, "protocol": true,
	"dial timeout": true, "pipe": true, "multisubnetfailover": true, "notraceid": true, "guid conversion": true,
	"timezone": true, "epa enabled": true,
	// read by name in msdsn/conn_str.go and azuread/configuration.go
	"columnencryption": true, "fedauth": true, "resource id": true, "clientcertpath": true,
	"applicationclientid": true, "additionallyallowedtenants": true, "clientassertion": true,
	"disableinstancediscovery": true, "sendcertificatechain": true, "serviceconnectionid": true, "systemtoken": true,
	"tokenfilepath": true, "userassertion": true,
	// integratedauth and integratedauth/krb5/krb5.go
	"authenticator": true, "krb5-configfile": true, "krb5-keytabfile": true, "krb5-credcachefile": true,
	"krb5-realm": true, "krb5-dnslookupkdc": true, "krb5-udppreferencelimit": true,
}

// mssqlSynonyms are msdsn's adoSynonyms (go-mssqldb v1.11.2 msdsn/conn_str.go L777-800): the key=value form's other
// names, each to its key.
var mssqlSynonyms = map[string]string{
	"app": "app name", "application name": "app name", "data source": "server", "address": "server",
	"network address": "server", "addr": "server", "user": "user id", "uid": "user id", "pwd": "password",
	"initial catalog": "database", "connect timeout": "connection timeout", "timeout": "connection timeout",
	"failover partner": "failoverpartner", "failover partner spn": "failoverpartnerspn",
	"application intent": "applicationintent", "trust server certificate": "trustservercertificate",
	"multi subnet failover": "multisubnetfailover", "host name in certificate": "hostnameincertificate",
	"server spn": "serverspn", "server certificate": "servercertificate", "wsid": "workstation id",
	"column encryption setting": "columnencryption",
}

// mssqlFedauth are the fedauth values go-mssqldb v1.11.2 knows, in its own spelling (azuread/configuration.go's
// constants); the driver compares them without case (strings.EqualFold, L109-211).
var mssqlFedauth = []string{
	"ActiveDirectoryDefault", "ActiveDirectoryIntegrated", "ActiveDirectoryPassword", "ActiveDirectoryInteractive",
	"ActiveDirectoryMSI", "ActiveDirectoryManagedIdentity", "ActiveDirectoryApplication",
	"ActiveDirectoryServicePrincipal", "ActiveDirectoryServicePrincipalAccessToken", "ActiveDirectoryDeviceCode",
	"ActiveDirectoryAzCli", "ActiveDirectoryAzureDeveloperCli", "ActiveDirectoryAzurePipelines",
	"ActiveDirectoryEnvironment", "ActiveDirectoryWorkloadIdentity", "ActiveDirectoryClientAssertion",
	"ActiveDirectoryOnBehalfOf",
}

// pgKeys are the PostgreSQL keys: pgx v5.12.0's pgconn/config.go connection keys (notRuntimeParams, L516-541, and
// dbname, the libpq spelling of database, L133) and libpq's own keywords (PostgreSQL 18, libpq-connect.html section
// 32.1.2, "Parameter Key Words", read 2026-12-07; libpq is not a module go.mod pins). pgconn compares a key as it is
// written: any other name - 'SSLMODE' too - it sends to the server as a setting.
var pgKeys = map[string]bool{
	// pgconn
	"host": true, "port": true, "database": true, "dbname": true, "user": true, "password": true, "passfile": true,
	"connect_timeout": true, "sslmode": true, "sslkey": true, "sslcert": true, "sslcertmode": true, "sslrootcert": true,
	"sslnegotiation": true, "sslpassword": true, "sslsni": true, "krbspn": true, "krbsrvname": true,
	"target_session_attrs": true, "service": true, "servicefile": true, "min_protocol_version": true,
	"max_protocol_version": true, "channel_binding": true, "require_auth": true,
	// libpq 18
	"hostaddr": true, "client_encoding": true, "options": true, "application_name": true,
	"fallback_application_name": true, "keepalives": true, "keepalives_idle": true, "keepalives_interval": true,
	"keepalives_count": true, "tcp_user_timeout": true, "replication": true, "gssencmode": true, "requiressl": true,
	"sslcompression": true, "sslkeylogfile": true, "sslcrl": true, "sslcrldir": true, "requirepeer": true,
	"ssl_min_protocol_version": true, "ssl_max_protocol_version": true, "gsslib": true, "gssdelegation": true,
	"scram_client_key": true, "scram_server_key": true, "load_balance_hosts": true, "oauth_issuer": true,
	"oauth_client_id": true, "oauth_client_secret": true, "oauth_scope": true,
	// pgx v5.12.0's own (conn.go L173-193: its ParseConfig takes them out of the settings it sends) and pgxpool's
	// (pgxpool/pool.go L383-465)
	"statement_cache_capacity": true, "description_cache_capacity": true, "default_query_exec_mode": true,
	"pool_max_conns": true, "pool_min_conns": true, "pool_min_idle_conns": true, "pool_max_conn_lifetime": true,
	"pool_max_conn_idle_time": true, "pool_health_check_period": true, "pool_max_conn_lifetime_jitter": true,
	"pool_ping_timeout": true,
}

// MSSQLKey is go-mssqldb's own spelling of a key as the driver compares it in the key=value form - the spaces around
// it trimmed, lower case, a synonym its key - or "" for a name the driver does not know. Only that form folds a
// synonym (msdsn splitConnectionString's adoSynonyms); a URL's and an ODBC string's keys are MSSQLPlainKey's.
func MSSQLKey(k string) string {
	k = strings.ToLower(strings.TrimSpace(k))
	if s, ok := mssqlSynonyms[k]; ok {
		k = s
	}
	if mssqlKeys[k] {
		return k
	}
	return ""
}

// MSSQLPlainKey is k in lower case when that is one of go-mssqldb's own keys, else "": a key as the driver reads it
// in a URL (splitConnectionStringURL keeps a query key in lower case, its spaces and all) and in the ODBC form
// (normalizeOdbcKey: lower case, its closing spaces dropped, which the ODBC reader here drops too), neither of which
// reads a synonym; and a key of a parsed string's Parameters, which the key=value form has already folded.
func MSSQLPlainKey(k string) string {
	if k = strings.ToLower(k); mssqlKeys[k] {
		return k
	}
	return ""
}

// MSSQLSynonym says whether k in lower case is one of go-mssqldb's synonyms (a key=value form's other name for a
// key, as the list spells it): in a URL or an ODBC string it is no key the driver reads.
func MSSQLSynonym(k string) bool {
	_, ok := mssqlSynonyms[strings.ToLower(k)]
	return ok
}

// MSSQLFedauth is go-mssqldb's own spelling of a fedauth value it knows (compared without case, as the driver does), or
// "" for any other value.
func MSSQLFedauth(v string) string {
	v = strings.TrimSpace(v)
	for _, f := range mssqlFedauth {
		if strings.EqualFold(v, f) {
			return f
		}
	}
	return ""
}

// PGKey is k when it is a PostgreSQL key as pgconn compares it (as written), else "".
func PGKey(k string) string {
	if pgKeys[k] {
		return k
	}
	return ""
}
