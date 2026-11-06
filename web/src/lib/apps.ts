// The applications NOCOne recognises on a server, what to call them, and how to turn on their own
// figures. Logos come from brand/apps; an application without one gets its initial.

export interface AppInfo {
  id: string
  title: string
  group: 'Web' | 'Database' | 'Cache' | 'DNS' | 'Mail' | 'Platform' | 'Monitoring' | 'Network' | 'Access'
  /** Its systemd service names, with * matching any text. */
  services: string[]
  /** A key in APP_LOGOS. */
  logo?: string
  /** The figures that matter most, in order, shown on its card. */
  highlights: string[]
  /** How to let NOCOne read its figures, beyond processor and memory. Empty when nothing is needed. */
  setup: string
}

export const APPS: AppInfo[] = [
  { id: 'nginx', title: 'NGINX', group: 'Web', services: ['nginx'], logo: 'nginx', highlights: ['requests', 'connections'], setup: 'Add a status page on 127.0.0.1 (location /nginx_status { stub_status; allow 127.0.0.1; deny all; }), and set NGINX_STATUS_URL if it isn’t http://127.0.0.1/nginx_status.' },
  { id: 'apache', title: 'Apache', group: 'Web', services: ['apache2', 'httpd'], logo: 'apache', highlights: ['requests', 'busy'], setup: 'Debian and Ubuntu turn on mod_status for 127.0.0.1 already. Set APACHE_STATUS_URL if it’s elsewhere.' },
  { id: 'mysql', title: 'MySQL', group: 'Database', services: ['mysql', 'mysqld'], logo: 'mysql', highlights: ['queries', 'connections', 'slow'], setup: 'Create a user with only the PROCESS privilege, and put its user and password in /etc/snmp/nocone-mysql.cnf under [client], readable by the Debian-snmp group.' },
  { id: 'mariadb', title: 'MariaDB', group: 'Database', services: ['mariadb'], logo: 'mariadb', highlights: ['queries', 'connections', 'slow'], setup: 'Create a user with only the PROCESS privilege, and put its user and password in /etc/snmp/nocone-mysql.cnf under [client], readable by the Debian-snmp group.' },
  { id: 'postgresql', title: 'PostgreSQL', group: 'Database', services: ['postgresql', 'postgresql@*'], logo: 'postgresql', highlights: ['commits', 'connections', 'cache_hits'], setup: 'Create a role in the pg_monitor group, and set POSTGRES_DSN, for example host=127.0.0.1 user=nocone_monitor password=… dbname=postgres.' },
  { id: 'redis', title: 'Redis', group: 'Cache', services: ['redis-server', 'redis', 'redis@*', 'valkey*'], logo: 'redis', highlights: ['commands', 'clients', 'memory'], setup: 'Works as it is on 127.0.0.1:6379. Set REDIS_PASSWORD if it needs one.' },
  { id: 'memcached', title: 'Memcached', group: 'Cache', services: ['memcached'], highlights: ['hits', 'connections', 'memory'], setup: 'Works as it is on 127.0.0.1:11211, with nc installed.' },
  { id: 'mongodb', title: 'MongoDB', group: 'Database', services: ['mongod', 'mongodb'], logo: 'mongodb', highlights: [], setup: '' },
  { id: 'php', title: 'PHP-FPM', group: 'Web', services: ['php*-fpm'], logo: 'php', highlights: ['requests', 'active', 'queue'], setup: 'Turn on pm.status_path in the pool, serve it on 127.0.0.1, and set PHPFPM_STATUS_URL.' },
  { id: 'haproxy', title: 'HAProxy', group: 'Web', services: ['haproxy'], highlights: ['requests', 'connections'], setup: 'Give its stats socket to a group snmpd is in, and set HAPROXY_SOCKET if it isn’t /run/haproxy/admin.sock. Needs socat.' },
  { id: 'docker', title: 'Docker', group: 'Platform', services: ['docker'], logo: 'docker', highlights: ['running', 'stopped'], setup: 'snmpd’s user must be in the docker group, which gives it control of Docker, so think before doing it.' },
  { id: 'elasticsearch', title: 'Elasticsearch', group: 'Database', services: ['elasticsearch', 'opensearch'], logo: 'elasticsearch', highlights: ['health', 'nodes', 'unassigned'], setup: 'Works as it is on http://127.0.0.1:9200 without a password. Set ELASTICSEARCH_URL otherwise.' },
  { id: 'rabbitmq', title: 'RabbitMQ', group: 'Platform', services: ['rabbitmq-server'], logo: 'rabbitmq', highlights: ['messages', 'consumers'], setup: 'Turn on the management plugin, create a monitoring user, and set RABBITMQ_USER and RABBITMQ_PASSWORD.' },
  { id: 'tomcat', title: 'Apache Tomcat', group: 'Web', services: ['tomcat*'], logo: 'apachetomcat', highlights: [], setup: '' },
  { id: 'grafana', title: 'Grafana', group: 'Monitoring', services: ['grafana-server', 'grafana'], logo: 'grafana', highlights: [], setup: '' },
  { id: 'prometheus', title: 'Prometheus', group: 'Monitoring', services: ['prometheus'], logo: 'prometheus', highlights: [], setup: '' },
  { id: 'victoriametrics', title: 'VictoriaMetrics', group: 'Monitoring', services: ['victoria-metrics', 'victoriametrics'], logo: 'victoriametrics', highlights: ['inserted', 'rows', 'free_disk'], setup: 'Works as it is on http://127.0.0.1:8428. Set VICTORIAMETRICS_URL for another port.' },
  { id: 'clickhouse', title: 'ClickHouse', group: 'Database', services: ['clickhouse-server'], logo: 'clickhouse', highlights: [], setup: '' },
  { id: 'influxdb', title: 'InfluxDB', group: 'Database', services: ['influxdb', 'influxd'], logo: 'influxdb', highlights: [], setup: '' },
  { id: 'caddy', title: 'Caddy', group: 'Web', services: ['caddy'], logo: 'caddy', highlights: [], setup: '' },
  { id: 'dovecot', title: 'Dovecot', group: 'Mail', services: ['dovecot'], logo: 'dovecot', highlights: [], setup: '' },
  { id: 'openvpn', title: 'OpenVPN', group: 'Network', services: ['openvpn', 'openvpn@*', 'openvpn-server@*'], logo: 'openvpn', highlights: ['clients'], setup: 'Set OPENVPN_STATUS_FILE to its status file, readable by snmpd’s user.' },
  { id: 'bind', title: 'BIND', group: 'DNS', services: ['named', 'bind9'], highlights: ['queries', 'servfail'], setup: 'Add statistics-channels { inet 127.0.0.1 port 8053 allow { 127.0.0.1; }; }; and set BIND_STATS_URL to http://127.0.0.1:8053.' },
  { id: 'pdns-recursor', title: 'PowerDNS Recursor', group: 'DNS', services: ['pdns-recursor'], highlights: ['queries', 'hits', 'servfail'], setup: 'Turn on its web server and API on 127.0.0.1, and set PDNS_RECURSOR_API_KEY (and PDNS_RECURSOR_URL if not port 8082).' },
  { id: 'dnsdist', title: 'dnsdist', group: 'DNS', services: ['dnsdist'], highlights: ['queries', 'hits', 'latency'], setup: 'Turn on webserver() with an API key on 127.0.0.1, and set DNSDIST_API_KEY (and DNSDIST_URL if not port 8083).' },
  { id: 'unbound', title: 'Unbound', group: 'DNS', services: ['unbound'], highlights: ['queries', 'hits'], setup: 'Turn on remote-control and let snmpd’s user read its keys.' },
  { id: 'postfix', title: 'Postfix', group: 'Mail', services: ['postfix', 'postfix@*'], highlights: ['queue'], setup: '' },
  { id: 'ssh', title: 'OpenSSH', group: 'Access', services: ['ssh', 'sshd'], highlights: ['sessions'], setup: '' },
]

function matchStar(pattern: string, name: string) {
  const parts = pattern.split('*').map(p => p.replace(/[.+?^${}()|[\]\\]/g, '\\$&'))
  return new RegExp(`^${parts.join('.*')}$`).test(name)
}

/** The application a systemd service belongs to, if NOCOne knows it. */
export function appFor(service: string): AppInfo | undefined {
  return APPS.find(a => a.services.some(p => matchStar(p, service)))
}

/** A programming language runtime a server has installed, as nocone-versions names it. */
export interface RuntimeInfo { title: string; logo?: string; about: string }

export const RUNTIMES: Record<string, RuntimeInfo> = {
  php: { title: 'PHP', logo: 'php', about: 'PHP-FPM and command-line PHP' },
  nodejs: { title: 'Node.js', logo: 'nodedotjs', about: 'Node.js, npm and pm2' },
  python: { title: 'Python', logo: 'python', about: 'Python 3' },
  java: { title: 'Java', logo: 'openjdk', about: 'The Java runtime' },
  ruby: { title: 'Ruby', logo: 'ruby', about: 'Ruby, Puma and Unicorn' },
  go: { title: 'Go', logo: 'go', about: 'The Go toolchain; Go programs run on their own' },
  dotnet: { title: '.NET', logo: 'dotnet', about: 'The .NET runtime' },
  perl: { title: 'Perl', logo: 'perl', about: 'Perl 5' },
}
