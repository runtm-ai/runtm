// Keep the smoke app's database inside its disposable working directory.
import { betterAuth } from 'better-auth';
import Database from 'better-sqlite3';

export const handler = betterAuth({
  secret: process.env.AUTH_SECRET,
  database: new Database(process.env.AUTH_DATABASE_PATH!),
  emailAndPassword: { enabled: true },
});
