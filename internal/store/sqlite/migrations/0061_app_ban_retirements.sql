UPDATE app_bans SET state = json_object('Records', json(state));
