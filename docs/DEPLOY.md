# Deploy: Netlify (UI) + Render (API) + Neon (PostgreSQL)

สถาปัตยกรรม: browser -> Netlify (static UI, proxy `/api/*`) -> Render (Go API, Docker) -> Neon (PostgreSQL).
Browser คุยกับ origin ของ Netlify เท่านั้น จึงไม่มี CORS. ไฟล์ที่เกี่ยวข้อง: `netlify.toml`,
`scripts/netlify-build.sh`, `render.yaml`, `make migrate-remote`.

## 1. Neon (database)

1. สร้าง project ที่ Neon (เลือก region ใกล้ Render เช่น Singapore) และ database เช่น `neondb`.
2. Dashboard -> Connect -> copy connection string. ใช้ **direct** connection (ไม่ใช่ `-pooler`) เพราะ app
   ใช้ transaction + `SET LOCAL` และ `SELECT ... FOR UPDATE`; pooled (PgBouncer transaction mode) ไม่เหมาะ.
3. Neon บังคับ TLS: ต้องมี `sslmode=require` (หรือ `verify-full`).
   `require` เข้ารหัสแต่ไม่ verify host; production ควรใช้ `verify-full` พร้อม root CA ถ้าทำได้.

## 2. Migrate (ครั้งเดียว บน database ว่าง)

ต้องมี `psql` ในเครื่อง. migration `0001_init.up.sql` ไม่ idempotent และไม่มี version table ห้ามรันซ้ำ.

```bash
make migrate-remote REMOTE_DB_URL='postgres://USER:PASSWORD@HOST/neondb?sslmode=require'
```

ถ้า `REMOTE_DB_URL` ว่าง target จะปฏิเสธ. อย่าใส่ URL จริงลงไฟล์หรือ commit.

## 3. Render (API)

1. Render -> New -> Blueprint -> เชื่อม GitHub repo `sweetcandy273/room-booking` (branch ที่มี `render.yaml`).
2. Render จะสร้าง service `room-booking-api` (Docker, plan free, region singapore) และถาม `DB_DSN`
   (`sync: false` คือ secret ที่ตั้งใน dashboard).
3. ใส่ `DB_DSN`. driver (gorm postgres -> pgx) รับได้ทั้งสองรูปแบบ ใช้ keyword form เพื่อให้ตรงกับ README:

   ```
   host=ep-xxxx.ap-southeast-1.aws.neon.tech user=USER password=PASSWORD dbname=neondb port=5432 sslmode=require TimeZone=UTC
   ```

   URL form ก็ใช้ได้: `postgres://USER:PASSWORD@HOST/neondb?sslmode=require&TimeZone=UTC`
   (ต้อง URL-encode อักขระพิเศษใน password). ต้องคง `TimeZone=UTC` ไว้.
4. รอ deploy เสร็จ แล้วตรวจ: `curl -i https://<service>.onrender.com/healthz` -> `204`
   และ `curl -i https://<service>.onrender.com/readyz` -> `204` (ถ้า 503 = DSN/TLS/DB ผิด ดู Logs).
5. Env อื่นถูกตั้งใน `render.yaml`: `DB_DRIVER=postgres`, `HTTP_ADDR=:8080`, `PORT=8080`, `DEFAULT_TZ=Asia/Bangkok`,
   `DB_MAX_OPEN_CONNS=5`, `DB_MAX_IDLE_CONNS=2`, `DB_CONN_MAX_LIFETIME=5m`. (แอปอ่านแค่ `HTTP_ADDR`; `PORT` มีไว้ให้ Render route.)
   จำนวน connection ต่อ instance = `DB_MAX_OPEN_CONNS + 1` (readiness pool).

URL ของ Render เองก็เสิร์ฟ UI เต็มรูปแบบ (embedded ใน binary) ที่ `/` จึงใช้ทดสอบ backend ได้โดยไม่ต้องมี Netlify.

## 4. Netlify (UI)

1. Netlify -> Add new site -> Import from Git -> เลือก repo `sweetcandy273/room-booking`.
2. Build settings อ่านจาก `netlify.toml` อัตโนมัติ (command `sh scripts/netlify-build.sh`, publish `dist`). ไม่ต้องใช้ npm/Go.
3. Site configuration -> Environment variables: `BACKEND_URL` = `https://<service>.onrender.com`
   (ต้องขึ้นต้น `https://` ไม่มี path; ถ้าว่างหรือไม่ใช่ https build จะ fail พร้อมข้อความ).
4. Deploy. สคริปต์สร้าง `dist/_redirects`: `/api/*  ${BACKEND_URL}/api/:splat  200!`.
5. เปลี่ยน `BACKEND_URL` ภายหลัง ต้อง trigger deploy ใหม่ (Clear cache and deploy).

## 5. Smoke test

```bash
UI=https://<site>.netlify.app
curl -i  $UI/                                  # 200, CSP/HSTS headers
curl -i  $UI/static/app.js                     # 200, Cache-Control: no-cache
curl -i  "$UI/api/v1/rooms?page=1&page_size=20"   # 200 via proxy
curl -i -X POST $UI/api/v1/rooms -H 'Content-Type: application/json' -d '{"name":"Smoke","capacity":4}'   # 201
```

แล้วเปิด `$UI/` ในเบราว์เซอร์: สร้างห้อง จองห้อง ยกเลิก. (ห้อง "Smoke" เป็นข้อมูลจริงใน DB ลบเองได้ที่ Neon SQL editor.)

## ข้อจำกัด / ข้อควรระวัง

- **Render free หลับเมื่อไม่มี traffic (~15 นาที)**: request แรกช้า (cold start อาจหลายสิบวินาที).
  Netlify proxy timeout ราว 26 วินาที จึงอาจได้ 502/504 ครั้งแรก; refresh ซ้ำเมื่อ backend ตื่นแล้ว
  หรือเปิด `/healthz` ของ Render ก่อน. Neon free compute ก็ suspend เมื่อ idle เช่นกัน (ตื่นใน ~1 วินาที);
  `REQUEST_TIMEOUT=5s` อาจให้ 503 `/problems/busy` ในคำขอแรกหลัง DB หลับ ให้ลองใหม่.
- ไม่มี authentication และ rate limit (ดู README Known limitations). URL สาธารณะ ใครก็เรียก API ได้.
- Rollback: Netlify -> Deploys -> Publish deploy เวอร์ชันก่อน; Render -> Events -> Rollback. Schema ไม่มี migration
  ถัดไป จึงไม่ต้อง rollback DB; `migrations/postgres/0001_init.down.sql` ลบข้อมูลทั้งหมด ห้ามใช้บน production.
- Free plan ไม่มี SLA; `render.yaml` ตั้ง `autoDeployTrigger: commit` (deploy ทุก push เข้า branch ที่ผูกไว้).
