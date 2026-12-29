local function rd(p) local f=assert(io.open(p)); local s=f:read("*a"):gsub("%s+$",""); f:close(); return s end
local b='ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/'
local function b64(d) return ((d:gsub('.',function(x) local r,c='',x:byte() for i=8,1,-1 do r=r..(c%2^i-c%2^(i-1)>0 and '1' or '0') end return r end)..'0000'):gsub('%d%d%d?%d?%d?%d?',function(x) if #x<6 then return '' end local c=0 for i=1,6 do c=c+(x:sub(i,i)=='1' and 2^(6-i) or 0) end return b:sub(c+1,c+1) end)..({'','==','='})[#d%3+1]) end
local home=os.getenv("HOME"); local auth="Basic "..b64("fsbench:"..rd(home.."/rdrs/password"))
local cols={}
for i=0,39 do cols[#cols+1]=string.format('{"column":"f_d%02d"}',i) end
for i=0,15 do cols[#cols+1]=string.format('{"column":"f_i%02d"}',i) end
for i=0,7 do cols[#cols+1]=string.format('{"column":"f_s%02d"}',i) end
cols=table.concat(cols,",")
local n=0
function setup(t) n=n+1; t:set("id",n) end
local B=tonumber(os.getenv("BATCH") or "100")
local NC=tonumber(os.getenv("NCOL") or "64")
local bodies={}
function init()
  math.randomseed(os.time()*1000+id)
  if NC==4 then cols='{"column":"f_d00"},{"column":"f_d20"},{"column":"f_i00"},{"column":"f_s00"}' end
  wrk.method="POST"; wrk.headers["Authorization"]=auth; wrk.headers["Content-Type"]="application/json"
  local rc = NC==0 and "" or ',"readColumns":['..cols..']'
  local after = ''
  if os.getenv("SHARED")=="1" then after = rc; rc = '' end
  for k=1,(B==1 and 2000 or 60) do
    local t={}
    for i=1,B do t[i]='{"method":"POST","relative-url":"fsbench/customer_features/pk-read","body":{"filters":[{"column":"customer_id","value":'..math.random(10000,99999)..'}]'..rc..'}}' end
    if B==1 then bodies[k]=wrk.format(nil,"/0.1.0/fsbench/customer_features/pk-read",nil,'{"filters":[{"column":"customer_id","value":'..math.random(10000,99999)..'}]'..rc..'}')
    else bodies[k]=wrk.format(nil,"/0.1.0/batch",nil,'{"operations":['..table.concat(t,",")..']'..after..'}') end
  end
end
local n=0
function request() n=n+1; return bodies[n%#bodies+1] end
local bad=0
function response(s,h,body) if s~=200 then bad=bad+1; if bad==1 then print("status",s,body:sub(1,150)) end end end
