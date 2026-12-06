#!/bin/sh
set -eu

php_pid=''
reverb_pid=''
cleanup() {
    trap - EXIT INT TERM
    [ -z "$reverb_pid" ] || kill "$reverb_pid" 2>/dev/null || true
    [ -z "$php_pid" ] || kill "$php_pid" 2>/dev/null || true
    killall crond 2>/dev/null || true
    wait 2>/dev/null || true
}
trap cleanup EXIT
trap 'exit 143' TERM
trap 'exit 130' INT

# Garante que a configuração de performance de OPcache/realpath esteja aplicada
if [ -f /var/www/html/docker/php-performance.ini ]; then
    cp /var/www/html/docker/php-performance.ini /usr/local/etc/php/conf.d/anirium-performance.ini
fi

if [ -f /var/www/html/docker/php-fpm-pool.conf ]; then
    cp /var/www/html/docker/php-fpm-pool.conf /usr/local/etc/php-fpm.d/zz-anirium.conf
fi

# Inicia o daemon de tarefas agendadas (Cron do Laravel a cada minuto)
crond -b -l 8

# Inicia o servidor WebSocket (Laravel Reverb) na porta interna 8081 com auto-restart
(
    while true; do
        su -s /bin/sh www-data -c 'cd /var/www/html && /usr/local/bin/php artisan reverb:start --host=0.0.0.0 --port=8081 >> /var/www/html/storage/logs/reverb.log 2>&1' || true
        sleep 2
    done
) &
reverb_pid=$!

php-fpm -F &
php_pid=$!

wait "$php_pid"
