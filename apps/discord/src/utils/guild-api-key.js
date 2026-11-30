const db = require('../store');
const config = require('../config');

async function resolveGuildApiKey(guildId) {
  const guildKey = guildId ? await db.getGuildApiKey(guildId) : null;
  return guildKey || config.QURL_API_KEY || null;
}

module.exports = { resolveGuildApiKey };
