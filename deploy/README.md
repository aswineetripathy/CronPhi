# Free cloud demo (Render + Neon)

This puts CronPhi on a public HTTPS address that anyone can open from a phone. It costs nothing:

- **Render** (free web service) runs one container with the main server and the game server
  (`deploy/Dockerfile`, `deploy/start.sh`, `render.yaml`).
- **Neon** (free Postgres) holds the data. Neon's free database does not expire. Render's free
  database is deleted after 30 days, so it isn't used here.

Why not Vercel: Vercel runs short serverless functions. CronPhi needs a long-running server with
WebSockets (live orders, the kitchen screen and games) and a background outbox worker.

## Free-tier limits

- After 15 minutes with no visits, the Render service goes to sleep. The next visit takes about a
  minute to wake it up. **Open the site a minute before you show it to someone.**
- A restart or redeploy ends any game rooms that are running. Orders are kept in the database.
- Neon's free plan allows 0.5 GB of data, which is far more than a demo needs.

## One-time setup (about 15 minutes)

1. **Neon.** Sign up at <https://neon.tech> and create a project (region: *AWS Asia Pacific
   (Singapore)*, Postgres 16 or newer). On the dashboard, click **Connect**, turn **off**
   "Connection pooling" and copy the connection string. It looks like
   `postgresql://neondb_owner:…@ep-….ap-southeast-1.aws.neon.tech/neondb?sslmode=require`.
   The direct, non-pooled connection is needed because the server uses `LISTEN`.

2. **Secrets.** On this computer, run:

   ```sh
   export PATH=$HOME/sdk/go/bin:$PATH
   scripts/cloud-demo.sh keys
   ```

   This prints five values and keeps them in `.deploy/keys.env`, which git ignores.
   **Keep that folder:** seeding uses the same keys.

3. **Render.** Sign up at <https://render.com> with GitHub and allow access to the CronPhi repo.
   Click **New → Blueprint**, pick the repo, and Render reads `render.yaml`. It asks for the six
   secret values: `DATABASE_URL` from Neon, plus the five from step 2. Click **Apply**.
   The first build takes 10–15 minutes because it downloads Godot to build the games. Later
   builds reuse that layer.

4. **Demo café.** When Render shows the service as *Live*, copy its address
   (e.g. `https://cronphi.onrender.com`) and run:

   ```sh
   DATABASE_URL='<the Neon string>' scripts/cloud-demo.sh seed https://cronphi.onrender.com
   ```

   This creates the menu, tables, staff and kitchen screen, then prints every link and
   sign-in (table QR links, waiter PINs, kitchen token, admin email, password and
   authenticator secret). To print them again later, run `scripts/cloud-demo.sh info`.

## Day to day

- Every push to `main` redeploys the site automatically. To turn that off, go to the
  service's **Settings → Auto-Deploy**.
- Logs are on the Render dashboard, under the service's **Logs** tab.
- To start over with an empty database, run `DROP SCHEMA public CASCADE; CREATE SCHEMA public;`
  in Neon's SQL editor. Then delete `.deploy/seeded`, redeploy, and run `seed` again.

## Using your own domain later

In Render, open **Settings → Custom Domains** and add the domain, then set `PUBLIC_BASE_URL`
to it. QR links follow that address, so download and print the QR cards again.
