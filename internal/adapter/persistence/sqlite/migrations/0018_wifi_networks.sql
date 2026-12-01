-- The reserved Wi-Fi on the networks the household ticks (#167).
-- networks: JSON ["<ap>", …], the networks it chose to reserve; '' when it
-- never chose (every network it closes, as before).
ALTER TABLE wifi_lock ADD COLUMN networks TEXT NOT NULL DEFAULT '';
