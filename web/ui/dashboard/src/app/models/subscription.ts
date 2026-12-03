import { DEVICE } from './device.model';
import { ENDPOINT } from './endpoint.model';
import { SOURCE } from './source.model';

export interface SUBSCRIPTION {
	created_at: string;
	endpoint: string;
	name: string;
    function: string;
	source: SOURCE;
	status: string;
	type: 'outgoing' | 'incoming';
	uid: string;
	project_id: string;
	updated_at: string;
	endpoint_metadata?: ENDPOINT;
	alert_config?: { count: number; threshold: string };
	retry_config?: { type: string; retry_count: number; duration: number };
	source_metadata?: SOURCE | null;
	has_event_type_filters?: boolean;
	filter_config?: { event_types: string[]; filter: { headers: string; body: string } } | null;
	delivery_mode?: 'at_least_once' | 'at_most_once';
	active_menu?: boolean;
	device_metadata: DEVICE;
}

export interface SUBSCRIPTION_CONFIG { uid: string, name: string, show: boolean }