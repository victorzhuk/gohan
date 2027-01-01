package redis

// scripts.go holds the EventLog Lua scripts. The sequence counter, stream
// append and tombstone check must run as one atomic unit, since Redis
// scripts are the only atomicity the streams log has. The envelope is
// encoded in Go and passed verbatim; the allocated sequence lives only in
// the stream id and the seq field, so the persisted bytes are never
// re-serialized. Both append scripts and the expiry scripts update the run
// sweep index in the same script, so a concurrent append can never lose or
// overwrite a score another command stamped.
//
// The index score is the run's oldest retained millisecond; the stream
// entry also carries the sub-millisecond remainder so expiry compares the
// full instant. Every EventLog key shares one hash tag, so the scripts run
// on one slot in Redis Cluster and standalone clients work unchanged.

// eventAppendScript allocates the next sequence, appends the envelope and
// stamps the run index in one unit. A failed XADD after INCR may leave a
// sequence gap: the error already fails the caller and Redis scripts do
// not roll back.
//
// The index score is the run's oldest retained instant, so the stamp only
// lowers it: a later append with a newer instant must not hide an older
// entry the sweep still has to drop.
//
// KEYS[1] sequence counter, KEYS[2] run stream, KEYS[3] run index.
// ARGV[1] recorded milliseconds, ARGV[2] nanosecond remainder,
// ARGV[3] envelope bytes, ARGV[4] capacity, ARGV[5] run id.
const eventAppendScript = `
local seq = redis.call('INCR', KEYS[1])
local args = {'XADD', KEYS[2]}
if tonumber(ARGV[4]) > 0 then
	args[#args + 1] = 'MAXLEN'
	args[#args + 1] = ARGV[4]
end
args[#args + 1] = tostring(seq) .. '-0'
args[#args + 1] = 'seq'
args[#args + 1] = tostring(seq)
args[#args + 1] = 't'
args[#args + 1] = ARGV[1]
args[#args + 1] = 'n'
args[#args + 1] = ARGV[2]
args[#args + 1] = 'e'
args[#args + 1] = ARGV[3]
redis.call(unpack(args))
local score = redis.call('ZSCORE', KEYS[3], ARGV[5])
if not score or tonumber(ARGV[1]) < tonumber(score) then
	redis.call('ZADD', KEYS[3], ARGV[1], ARGV[5])
end
return seq
`

// eventCompactionScript checks the publication tombstone and, for a new
// identity only, allocates the sequence, records the fingerprint, appends
// the stamped event and stamps the run index in one unit.
//
// KEYS[1] sequence counter, KEYS[2] run stream, KEYS[3] tombstone hash,
// KEYS[4] run index.
// ARGV[1] publication id, ARGV[2] fingerprint, ARGV[3] recorded
// milliseconds, ARGV[4] nanosecond remainder, ARGV[5] envelope bytes,
// ARGV[6] capacity, ARGV[7] run id.
// Returns {new, stored-fingerprint}: new is 1 only when the identity was
// never seen before.
const eventCompactionScript = `
local existing = redis.call('HGET', KEYS[3], ARGV[1])
if existing then
	return {0, existing}
end
local seq = redis.call('INCR', KEYS[1])
redis.call('HSET', KEYS[3], ARGV[1], ARGV[2])
local args = {'XADD', KEYS[2]}
if tonumber(ARGV[6]) > 0 then
	args[#args + 1] = 'MAXLEN'
	args[#args + 1] = ARGV[6]
end
args[#args + 1] = tostring(seq) .. '-0'
args[#args + 1] = 'seq'
args[#args + 1] = tostring(seq)
args[#args + 1] = 't'
args[#args + 1] = ARGV[3]
args[#args + 1] = 'n'
args[#args + 1] = ARGV[4]
args[#args + 1] = 'e'
args[#args + 1] = ARGV[5]
redis.call(unpack(args))
local score = redis.call('ZSCORE', KEYS[4], ARGV[7])
if not score or tonumber(ARGV[3]) < tonumber(score) then
	redis.call('ZADD', KEYS[4], ARGV[3], ARGV[7])
end
return {1, ARGV[2]}
`

// eventExpireRunScript drops one run's entries strictly before the cutoff
// and updates its run index score in the same atomic step. Entries compare
// by millisecond plus the stored nanosecond remainder, so a sub-millisecond
// cutoff keeps full precision. A run with no retained entries leaves the
// index; its sequence counter and tombstones stay untouched.
//
// KEYS[1] run stream, KEYS[2] run index.
// ARGV[1] run id, ARGV[2] cutoff milliseconds, ARGV[3] cutoff nanosecond
// remainder.
const eventExpireRunScript = `
local cutms = tonumber(ARGV[2])
local cutns = tonumber(ARGV[3])
local entries = redis.call('XRANGE', KEYS[1], '-', '+')
local drop = {}
local oldest = nil
for _, entry in ipairs(entries) do
	local fields = entry[2]
	local t, n = nil, 0
	for i = 1, #fields, 2 do
		if fields[i] == 't' then
			t = tonumber(fields[i + 1])
		elseif fields[i] == 'n' then
			n = tonumber(fields[i + 1]) or 0
		end
	end
	if t == nil then
		return redis.error_reply('event expire: entry ' .. entry[1] .. ': unparseable t')
	end
	if t < cutms or (t == cutms and n < cutns) then
		drop[#drop + 1] = entry[1]
	elseif oldest == nil or t < oldest then
		oldest = t
	end
end
local i = 1
while i <= #drop do
	local j = math.min(i + 499, #drop)
	redis.call('XDEL', KEYS[1], unpack(drop, i, j))
	i = j + 1
end
if oldest == nil then
	redis.call('ZREM', KEYS[2], ARGV[1])
else
	redis.call('ZADD', KEYS[2], string.format('%.0f', oldest), ARGV[1])
end
return #drop
`

// eventEraseRunScript removes one run's stream, sequence counter,
// compaction tombstones and index entry together. Returns the number of
// stream entries removed.
//
// KEYS[1] run stream, KEYS[2] sequence counter, KEYS[3] tombstone hash,
// KEYS[4] run index. ARGV[1] run id.
const eventEraseRunScript = `
local count = redis.call('XLEN', KEYS[1])
redis.call('DEL', KEYS[1], KEYS[2], KEYS[3])
redis.call('ZREM', KEYS[4], ARGV[1])
return count
`

// firstSeqScript returns the oldest retained sequence and the counter in
// one atomic step: {-1, next} when the stream holds nothing.
const firstSeqScript = `
local next = redis.call('GET', KEYS[1])
local entries = redis.call('XRANGE', KEYS[2], '-', '+', 'COUNT', 1)
if #entries > 0 then
	local seq = string.match(entries[1][1], '^(%d+)-')
	return {tonumber(seq), tonumber(next) or 0}
end
return {-1, tonumber(next) or 0}
`
